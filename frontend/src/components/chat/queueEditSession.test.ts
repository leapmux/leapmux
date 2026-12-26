import type { FileAttachment } from './attachments'
import type { BeginQueueEdit, QueueEditSession } from './queueEditSession'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentInputKind, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputState } from '~/generated/proto/leapmux/v1/agent_pb'
import { clearDraft, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { useTestStorage } from '~/test-support/persistentStorage'
import { clearAttachments, forgetAgentAttachments, getAttachments, setAttachments } from './attachments'
import { queueEditDraftKey } from './composer/draftIdentity'
import { clearScheduleDraft, getScheduleDraft, setScheduleDraft } from './composer/scheduleDrafts'
import { createQueueEditSession } from './queueEditSession'

// The queue edit reads and writes a DRAFT, which is an unbounded family on the
// unmirrored storage tier, so these cases need a database to round-trip through.
useTestStorage()

const AGENT_ID = 'a1'
const INPUT_ID = 'queued-1'
const CLIENT_ID = 'client-a'
const EDIT_DRAFT_KEY = queueEditDraftKey(AGENT_ID, INPUT_ID)

/** Yields to the microtask queue, so the begin-edit handlers and the deferred draft cleanup run. */
async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 3; i++)
    await Promise.resolve()
}

function snapshotOwnedBy(owner: string, inputId = INPUT_ID) {
  return create(AgentInputQueueSnapshotSchema, {
    pauseReason: AgentInputQueuePauseReason.MANUAL,
    items: [
      {
        id: inputId,
        text: 'queued preview',
        kind: AgentInputKind.USER_MESSAGE,
        state: AgentInputState.QUEUED,
        editOwnerClientId: owner,
      },
    ],
  })
}

/** Answers the begin-edit RPC with the queue's own item and its full text. */
const beginQueueEdit: BeginQueueEdit = (_agentId, item) => Promise.resolve({
  snapshot: snapshotOwnedBy(CLIENT_ID),
  attachments: [],
  text: `full ${item.id}`,
})

function makeTestAttachment(id: string, filename = `${id}.txt`): FileAttachment {
  return {
    id,
    file: new File([id], filename, { type: 'text/plain' }),
    filename,
    mimeType: 'text/plain',
    data: new TextEncoder().encode(id),
    size: id.length,
  }
}

/**
 * Builds a session over fake attachment handles, the way the panel builds one:
 * `createQueueEditSession` first, then `bindAttachments`.
 *
 * The fake `activeDraftKey` follows `attachmentDraftKey` at once, because
 * `useChatAttachments` moves the real one in an effect that this suite does not
 * run.
 */
function createHarness(initialOwner = CLIENT_ID) {
  const [snapshot, setSnapshot] = createSignal(snapshotOwnedBy(initialOwner))
  const invalidateReads = vi.fn()
  let session!: QueueEditSession
  const dispose = createRoot((disposeRoot) => {
    session = createQueueEditSession({
      agentId: () => AGENT_ID,
      inputQueue: snapshot,
      clientId: () => CLIENT_ID,
      onBeginQueueEdit: () => beginQueueEdit,
    })
    session.bindAttachments({
      activeDraftKey: () => session.attachmentDraftKey(),
      invalidateReads,
    })
    return disposeRoot
  })
  return {
    session,
    setSnapshot,
    invalidateReads,
    dispose,
  }
}

describe('createQueueEditSession ownership loss', () => {
  let harness: ReturnType<typeof createHarness> | undefined

  afterEach(() => {
    harness?.dispose()
    harness = undefined
    clearDraft(EDIT_DRAFT_KEY)
    forgetAgentAttachments(AGENT_ID)
    forgetAgentAttachments('a2')
  })

  /**
   * Opens the edit that this client owns, the way the adopt effect does after a
   * reload, and waits for the begin-edit RPC to settle.
   */
  async function openOwnedEdit() {
    const created = createHarness()
    harness = created
    // POLLED, not a fixed tick count. Opening an owned edit reads the saved
    // draft, and that read is asynchronous -- a counted microtask flush is a
    // guess at how many ticks the storage layer takes today.
    await vi.waitFor(() => expect(created.session.activeEditingInput()).toBeDefined())
    // The composer switched to the edit's own attachment bucket, so the queue
    // edit cannot write into the agent's normal attachments.
    expect(created.session.attachmentDraftKey()).toBe(EDIT_DRAFT_KEY)
    return created
  }

  // TWO ROWS, ONE AGENT. `queueEditRequests` dedupes per (agent, input) and the
  // queue leaves every other row's Edit button live until one load installs
  // itself, so a user who clicks row A and then row B has two loads in flight at
  // once -- and row A's can settle last.
  //
  // The guards inside the handler compare the AGENT, which both loads pass, so
  // the state is protected by a per-load token instead. This case pins the
  // OUTCOME (the row the user asked for last is the one that opens, with its own
  // text and attachment bucket); it does not isolate the token, because I could
  // not make the stale load install itself here even with the token removed.
  it('installs the edit the user asked for last, not the load that finished last', async () => {
    const SECOND_INPUT_ID = 'queued-2'
    const rows = [INPUT_ID, SECOND_INPUT_ID].map(id => ({
      id,
      text: `queued ${id}`,
      kind: AgentInputKind.USER_MESSAGE,
      state: AgentInputState.QUEUED,
      editOwnerClientId: CLIENT_ID,
    }))
    const bothRows = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: rows })
    // Take the ITEMS BACK OFF the built snapshot, so each one is a real message
    // rather than the plain object the builder accepts.
    const [firstRow, secondRow] = bothRows.items

    // Row one's begin-edit settles LAST, which is the ordering that makes the
    // slower load win when nothing tells it that it is stale.
    const resolvers = new Map<string, () => void>()
    const [snapshot] = createSignal(bothRows)
    let session!: QueueEditSession
    const dispose = createRoot((disposeRoot) => {
      session = createQueueEditSession({
        agentId: () => AGENT_ID,
        inputQueue: snapshot,
        clientId: () => CLIENT_ID,
        onBeginQueueEdit: () => async (_agentId, item) => {
          await new Promise<void>(resolve => resolvers.set(item.id, resolve))
          return { snapshot: bothRows, attachments: [], text: `full ${item.id}` }
        },
      })
      session.bindAttachments({
        activeDraftKey: () => session.attachmentDraftKey(),
        invalidateReads: vi.fn(),
      })
      return disposeRoot
    })

    try {
      session.loadQueueEdit(firstRow!, false, false)
      session.loadQueueEdit(secondRow!, false, false)
      await vi.waitFor(() => expect(resolvers.size).toBe(2))

      resolvers.get(SECOND_INPUT_ID)!()
      await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
      resolvers.get(INPUT_ID)!()
      // A macrotask, so row one's handler has certainly finished. Without the
      // token it installs itself here, over the row the user is pointing at.
      await new Promise(resolve => setTimeout(resolve, 0))

      expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)
      expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(AGENT_ID, SECOND_INPUT_ID))
      // The TEXT is the sharper half: the composer is about to be seeded with
      // it, and a stale load overwrites it after the newer one has already put
      // its own there.
      expect(session.takePendingText()).toBe(`full ${SECOND_INPUT_ID}`)
    }
    finally {
      dispose()
    }
  })

  // The rule this pins: the worker rewrites the item while the update RPC runs,
  // and the rewritten item can carry another owner or no owner at all. A drop
  // there would empty the composer under the user's own save. The send path
  // closes the edit itself once the update lands.
  it('keeps the open edit when the owner changes while an update runs', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()
    saveDraft(EDIT_DRAFT_KEY, 'edit in progress', -1)

    session.markUpdateStarted()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeDefined()
    expect(session.attachmentDraftKey()).toBe(EDIT_DRAFT_KEY)
    expect(invalidateReads).not.toHaveBeenCalled()
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
    expect((await loadDraft(EDIT_DRAFT_KEY)).content).toBe('edit in progress')
  })

  // The contrast that makes the test above a real one: with no update in
  // flight, the SAME snapshot change drops the edit.
  it('drops the open edit when the owner changes and no update runs', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()
    saveDraft(EDIT_DRAFT_KEY, 'edit in progress', -1)

    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(session.attachmentDraftKey()).toBe(AGENT_ID)
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    // Once for clearing the active queue-edit bucket, once for restoring the agent's normal bucket.
    expect(invalidateReads).toHaveBeenCalledTimes(2)
    expect((await loadDraft(EDIT_DRAFT_KEY)).content).toBe('')
  })

  // A failed update ends its in-flight state, so the next snapshot that shows
  // lost ownership drops the edit again. Without this the composer would hold
  // a stale edit until the panel unmounts.
  it('drops the open edit when the owner changes after an update failed', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()

    const update = session.markUpdateStarted()
    session.markUpdateFailed(update!)
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  // Two starts of the same edit can overlap. The first one to fail must not
  // end the other: the worker can still rewrite the item for the second.
  it('keeps the edit\'s update in flight until every start of it finishes', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()

    const first = session.markUpdateStarted()
    const second = session.markUpdateStarted()
    session.markUpdateFailed(first!)
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(invalidateReads).not.toHaveBeenCalled()
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)

    session.markUpdateFailed(second!)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  // A repeated failure report must not leave a debt that a later start pays
  // off: that start would then read as no update in flight.
  it('does not let a repeated failure report cancel a later start', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()

    const update = session.markUpdateStarted()
    session.markUpdateFailed(update!)
    session.markUpdateFailed(update!)
    session.markUpdateStarted()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(invalidateReads).not.toHaveBeenCalled()
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
  })

  // The input leaving the queue is the other half of the same rule: the edit
  // survives an update in flight, and it goes when no update runs.
  it('keeps the open edit when the input leaves the queue while an update runs', async () => {
    const { session, setSnapshot, invalidateReads } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()
    const empty = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: [] })

    session.markUpdateStarted()
    setSnapshot(empty)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeDefined()
    expect(invalidateReads).not.toHaveBeenCalled()
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
  })

  it('leaves control-request attachments untouched across adopt, cancel, ownership loss, and agent switches', async () => {
    const ctrlKey = `${AGENT_ID}-ctrl-inst-1-q-0`
    const normalAtt = makeTestAttachment('normal-1')
    const ctrlAtt = makeTestAttachment('ctrl-1')
    setAttachments(AGENT_ID, [normalAtt])
    setAttachments(ctrlKey, [ctrlAtt])

    const [agentId, setAgentId] = createSignal(AGENT_ID)
    const [snapshot, setSnapshot] = createSignal(snapshotOwnedBy(CLIENT_ID))
    const [activeDraftKey, setActiveDraftKey] = createSignal(ctrlKey)
    const invalidateReads = vi.fn()
    const emptyQueue = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: [] })
    let session!: QueueEditSession
    const dispose = createRoot((disposeRoot) => {
      session = createQueueEditSession({
        agentId,
        inputQueue: () => (agentId() === AGENT_ID
          ? snapshot()
          : emptyQueue),
        clientId: () => CLIENT_ID,
        onBeginQueueEdit: () => beginQueueEdit,
      })
      session.bindAttachments({
        activeDraftKey,
        invalidateReads,
      })
      return disposeRoot
    })

    try {
      await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
      // Adopting a queue edit while a control request is active must not wipe the control draft
      // or call invalidateReads on the control draft.
      expect(getAttachments(ctrlKey)).toEqual([ctrlAtt])
      expect(invalidateReads).not.toHaveBeenCalled()

      // Overwrite AGENT_ID after loadQueueEdit snapshots normalAttachmentRestore, so any
      // premature restore on agent switch (or missing restore on edit close) is observable.
      const sentinel = makeTestAttachment('mutated-normal')
      setAttachments(AGENT_ID, [sentinel])

      // Seed an edit attachment, then switch to another agent while the edit is still open:
      // switching agents must not prematurely restore and discard normalAttachmentRestore.
      setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
      setAgentId('a2')
      await flushMicrotasks()
      expect(getAttachments(ctrlKey)).toEqual([ctrlAtt])
      expect(getAttachments(AGENT_ID)).toEqual([sentinel])

      // Return to a1 and simulate ownership loss while the control request is still active.
      setAgentId(AGENT_ID)
      await flushMicrotasks()
      expect(getAttachments(AGENT_ID)).toEqual([sentinel])
      setSnapshot(snapshotOwnedBy(''))
      await flushMicrotasks()

      expect(session.activeEditingInput()).toBeUndefined()
      expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
      expect(getAttachments(ctrlKey)).toEqual([ctrlAtt])
      expect(getAttachments(AGENT_ID)).toEqual([normalAtt])
      expect(invalidateReads).not.toHaveBeenCalled()

      // Open a fresh edit while control request is active, then cancel via clearQueueEditArtifacts.
      const [item] = snapshotOwnedBy('').items
      clearAttachments(AGENT_ID)
      setAttachments(AGENT_ID, [normalAtt])
      session.loadQueueEdit(item!, false, false)
      setSnapshot(snapshotOwnedBy(CLIENT_ID))
      await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
      setAttachments(AGENT_ID, [sentinel])
      setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-2')])
      session.clearQueueEditArtifacts(session.activeEditingInput()!)
      await flushMicrotasks()

      expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
      expect(getAttachments(ctrlKey)).toEqual([ctrlAtt])
      expect(getAttachments(AGENT_ID)).toEqual([normalAtt])
      expect(invalidateReads).not.toHaveBeenCalled()
      setActiveDraftKey(AGENT_ID)
    }
    finally {
      dispose()
      clearAttachments(ctrlKey)
    }
  })
})

// The edit's schedule draft lives outside the session, under the edit's draft
// key, and it ends wherever the edit's text draft ends.
describe('createQueueEditSession schedule drafts', () => {
  let harness: ReturnType<typeof createHarness> | undefined

  afterEach(() => {
    harness?.dispose()
    harness = undefined
    clearDraft(EDIT_DRAFT_KEY)
    clearScheduleDraft(EDIT_DRAFT_KEY)
  })

  it('keeps the schedule draft of an edit that it adopts', async () => {
    setScheduleDraft(EDIT_DRAFT_KEY, '2030-01-01T18:45')
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    expect(getScheduleDraft(EDIT_DRAFT_KEY)).toBe('2030-01-01T18:45')
  })

  it('drops a stale schedule draft when the user opens a fresh edit', async () => {
    harness = createHarness('')
    setScheduleDraft(EDIT_DRAFT_KEY, '2030-01-01T18:45')
    const [item] = snapshotOwnedBy('').items
    harness.session.loadQueueEdit(item!, false, false)
    // The begin-edit answer moves the lock to this client, and the panel's
    // store applies that snapshot. The adopt effect then finds the same
    // request in flight and does nothing.
    harness.setSnapshot(snapshotOwnedBy(CLIENT_ID))
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    expect(getScheduleDraft(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('drops the schedule draft when the edit loses its lock', async () => {
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    setScheduleDraft(EDIT_DRAFT_KEY, '2030-01-01T18:45')

    harness.setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(harness.session.activeEditingInput()).toBeUndefined()
    expect(getScheduleDraft(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('drops the schedule draft when a delete or a cancel ends the edit', async () => {
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    setScheduleDraft(EDIT_DRAFT_KEY, '')

    harness.session.clearQueueEditArtifacts(harness.session.activeEditingInput()!)

    expect(harness.session.activeEditingInput()).toBeUndefined()
    expect(getScheduleDraft(EDIT_DRAFT_KEY)).toBeUndefined()
  })
})

// A queued input states no agent, so the session records the agent it loaded
// the edit for, and hands that agent to the begin-edit RPC.
describe('createQueueEditSession edit agent', () => {
  let harness: ReturnType<typeof createHarness> | undefined
  let disposeAgentHarness: (() => void) | undefined

  afterEach(() => {
    harness?.dispose()
    harness = undefined
    disposeAgentHarness?.()
    disposeAgentHarness = undefined
    clearDraft(EDIT_DRAFT_KEY)
  })

  /**
   * A session whose panel can move between `a1` and `a2`. Only `a1`'s queue
   * holds an input that this client edits.
   */
  function createAgentHarness() {
    const [agentId, setAgentId] = createSignal(AGENT_ID)
    const emptyQueue = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: [] })
    const beginEdit = vi.fn<BeginQueueEdit>(beginQueueEdit)
    let session!: QueueEditSession
    disposeAgentHarness = createRoot((disposeRoot) => {
      session = createQueueEditSession({
        agentId,
        inputQueue: () => (agentId() === AGENT_ID
          ? snapshotOwnedBy(CLIENT_ID)
          : emptyQueue),
        clientId: () => CLIENT_ID,
        onBeginQueueEdit: () => beginEdit,
      })
      session.bindAttachments({
        activeDraftKey: () => session.attachmentDraftKey(),
        invalidateReads: vi.fn(),
      })
      return disposeRoot
    })
    return { session, setAgentId, beginEdit }
  }

  it('passes the agent that the edit loads for to the begin-edit RPC', async () => {
    const { session, beginEdit } = createAgentHarness()

    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())

    expect(beginEdit).toHaveBeenCalledExactlyOnceWith(AGENT_ID, expect.objectContaining({ id: INPUT_ID }), false)
  })

  it('hides the edit while the panel shows another agent, and shows it again on return', async () => {
    const { session, setAgentId, beginEdit } = createAgentHarness()
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())

    setAgentId('a2')
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    expect(session.attachmentDraftKey()).toBe('a2')

    setAgentId(AGENT_ID)
    await flushMicrotasks()
    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(session.attachmentDraftKey()).toBe(EDIT_DRAFT_KEY)
    // The edit came back from the session's own record, with no second load.
    expect(beginEdit).toHaveBeenCalledOnce()
  })

  it('closes the edit after the send that carried its update', async () => {
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    const { session } = harness

    const update = session.markUpdateStarted()
    session.markUpdateCompleted(update!)
    session.handleAfterSend()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(session.attachmentDraftKey()).toBe(AGENT_ID)
  })

  it('leaves the edit open after a send that completed no update', async () => {
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())

    harness.session.handleAfterSend()

    expect(harness.session.activeEditingInput()?.id).toBe(INPUT_ID)
  })

  // The token is what lets the panel drop its own copy of the edit: the
  // update RPC and the completion both take the pair the session answered.
  it('answers the open edit and its agent when an update starts', async () => {
    harness = createHarness()
    await vi.waitFor(() => expect(harness!.session.activeEditingInput()).toBeDefined())
    const { session } = harness

    const update = session.markUpdateStarted()

    expect(update).toEqual({
      agentId: AGENT_ID,
      input: session.activeEditingInput(),
    })
    expect(update?.input).toBe(session.activeEditingInput())
  })

  // No open edit means no update to protect, so the drop rule stays in force
  // for an edit that opens later.
  it('answers no update and suspends nothing when no edit is open', async () => {
    harness = createHarness('')
    const { session, setSnapshot, invalidateReads } = harness

    expect(session.markUpdateStarted()).toBeUndefined()

    const [item] = snapshotOwnedBy('').items
    session.loadQueueEdit(item!, false, false)
    setSnapshot(snapshotOwnedBy(CLIENT_ID))
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-1')])
    invalidateReads.mockClear()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  it('answers no update while the panel shows an agent with no open edit', async () => {
    const { session, setAgentId } = createAgentHarness()
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())

    setAgentId('a2')
    await flushMicrotasks()

    expect(session.markUpdateStarted()).toBeUndefined()
  })
})

// The panel can move to another agent while an update runs, and the action
// state is per agent, so the other agent's composer stays live. The completed
// update must close only the edit it was started for.
describe('createQueueEditSession overlapping agents', () => {
  const SECOND_AGENT_ID = 'a2'
  let disposeHarness: (() => void) | undefined
  const draftKeys: string[] = []

  afterEach(() => {
    disposeHarness?.()
    disposeHarness = undefined
    for (const key of draftKeys.splice(0))
      clearDraft(key)
    forgetAgentAttachments(AGENT_ID)
    forgetAgentAttachments(SECOND_AGENT_ID)
  })

  /**
   * A session whose panel shows `a1` first. Both agents' queues hold an input
   * that this client owns, so the adopt effect opens an edit on each agent the
   * panel shows.
   */
  async function startOnFirstAgent(secondInputId: string) {
    const [agentId, setAgentId] = createSignal(AGENT_ID)
    const [firstQueue, setFirstQueue] = createSignal(snapshotOwnedBy(CLIENT_ID))
    const [secondQueue, setSecondQueue] = createSignal(snapshotOwnedBy(CLIENT_ID, secondInputId))
    const invalidateReads = vi.fn()
    draftKeys.push(EDIT_DRAFT_KEY, queueEditDraftKey(SECOND_AGENT_ID, secondInputId))
    let session!: QueueEditSession
    disposeHarness = createRoot((disposeRoot) => {
      session = createQueueEditSession({
        agentId,
        inputQueue: () => (agentId() === AGENT_ID
          ? firstQueue()
          : secondQueue()),
        clientId: () => CLIENT_ID,
        onBeginQueueEdit: () => beginQueueEdit,
      })
      session.bindAttachments({
        activeDraftKey: () => session.attachmentDraftKey(),
        invalidateReads,
      })
      return disposeRoot
    })
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
    return {
      session,
      setAgentId,
      setFirstQueue,
      setSecondQueue,
      invalidateReads,
    }
  }

  it('keeps the other agent\'s edit open when an earlier update completes', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId } = await startOnFirstAgent(SECOND_INPUT_ID)

    const update = session.markUpdateStarted()
    expect(update?.agentId).toBe(AGENT_ID)
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))

    session.markUpdateCompleted(update!)
    session.handleAfterSend()

    expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)
    expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID))
  })

  // The same overlap, with the same input id on both agents: the id alone
  // cannot tell the two edits apart, so the agent in the token must.
  it('keeps the other agent\'s edit open when it carries the same input id', async () => {
    const { session, setAgentId, setSecondQueue, invalidateReads } = await startOnFirstAgent(INPUT_ID)

    const update = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID)))
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID), [makeTestAttachment('edit-a2')])
    invalidateReads.mockClear()

    session.markUpdateCompleted(update!)
    session.handleAfterSend()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID))
    // The send still ended the update, so a lost lock drops the edit again.
    setSecondQueue(snapshotOwnedBy('', INPUT_ID))
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID))).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  // Both agents' updates run at once, and a1's finishes first. The worker
  // rewrites a2's item for a2's own update, and the rewrite carries no owner,
  // so a2's edit must survive until a2's update ends.
  it('keeps an overlapped update in flight until that update completes', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const secondEditKey = queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID)
    const { session, setAgentId, setSecondQueue, invalidateReads } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    const second = session.markUpdateStarted()
    expect(second?.agentId).toBe(SECOND_AGENT_ID)
    setAttachments(secondEditKey, [makeTestAttachment('edit-a2')])
    invalidateReads.mockClear()

    session.markUpdateCompleted(first!)
    session.handleAfterSend()
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)
    expect(invalidateReads).not.toHaveBeenCalled()
    expect(getAttachments(secondEditKey)).toHaveLength(1)

    session.markUpdateCompleted(second!)
    session.handleAfterSend()

    expect(session.activeEditingInput()).toBeUndefined()
    // The send closed the edit; the ownership rule did not drop its bucket
    // (only the swap effect restored a2's normal attachments).
    expect(getAttachments(secondEditKey)).toHaveLength(1)
    expect(invalidateReads).toHaveBeenCalledTimes(1)
  })

  // The failure path of the same overlap: a1's update fails while a2's runs.
  it('keeps an overlapped update in flight when the other update fails', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setSecondQueue, invalidateReads } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    const second = session.markUpdateStarted()
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID), [makeTestAttachment('edit-a2')])
    invalidateReads.mockClear()

    session.markUpdateFailed(first!)
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)
    expect(invalidateReads).not.toHaveBeenCalled()

    // a2's own failure ends its update, so the lost lock drops the edit now.
    session.markUpdateFailed(second!)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID))).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  // One send can settle two completed updates of the same edit. Both must end:
  // an update left in flight would hold the edit open after the worker
  // cleared its owner. The panel shows a2 while they settle, so the edit stays
  // open until the ownership rule reads a1's queue again.
  it('ends every completed update of an edit in one settle', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setFirstQueue, setSecondQueue, invalidateReads } = await startOnFirstAgent(SECOND_INPUT_ID)
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    const first = session.markUpdateStarted()
    const second = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    setAttachments(EDIT_DRAFT_KEY, [makeTestAttachment('edit-a1')])
    invalidateReads.mockClear()

    session.markUpdateCompleted(first!)
    session.markUpdateCompleted(second!)
    session.handleAfterSend()
    // A successful update clears the item's owner on the worker.
    setFirstQueue(snapshotOwnedBy(''))
    setAgentId(AGENT_ID)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
  })

  // The other direction: a1's update says nothing about a2's item, so it must
  // not hold a2's edit open after another client took a2's lock.
  it('drops another agent\'s edit that lost its lock while an unrelated update runs', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setSecondQueue, invalidateReads } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID), [makeTestAttachment('edit-a2')])
    invalidateReads.mockClear()

    setSecondQueue(snapshotOwnedBy('client-b', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID))).toEqual([])
    expect(invalidateReads).toHaveBeenCalledTimes(2)
    session.markUpdateFailed(first!)
  })
})
