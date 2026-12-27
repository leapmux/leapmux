import type { BeginQueueEdit, QueueEditSession } from './queueEditSession'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { AgentInputKind, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputState } from '~/generated/proto/leapmux/v1/agent_pb'
import { deleteAccountData } from '~/lib/browserStorage'
import { clearDraft, loadDraft, saveDraft } from '~/lib/editor/draftPersistence'
import { testAttachment } from '~/test-support/attachments'
import { useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT } from '~/test-support/testAccount'
import { getAttachments, setAttachments } from './attachments'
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

/** Builds a session for the agent `a1`, whose queue holds one input that `initialOwner` edits. */
function createHarness(initialOwner = CLIENT_ID) {
  const [snapshot, setSnapshot] = createSignal(snapshotOwnedBy(initialOwner))
  let session!: QueueEditSession
  const dispose = createRoot((disposeRoot) => {
    session = createQueueEditSession({
      agentId: () => AGENT_ID,
      inputQueue: snapshot,
      clientId: () => CLIENT_ID,
      onBeginQueueEdit: () => beginQueueEdit,
    })
    return disposeRoot
  })
  return {
    session,
    setSnapshot,
    dispose,
  }
}

describe('createQueueEditSession ownership loss', () => {
  let harness: ReturnType<typeof createHarness> | undefined

  afterEach(() => {
    harness?.dispose()
    harness = undefined
    clearDraft(EDIT_DRAFT_KEY)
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
      expect(session.takePendingText(queueEditDraftKey(AGENT_ID, SECOND_INPUT_ID))).toBe(`full ${SECOND_INPUT_ID}`)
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
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
    saveDraft(EDIT_DRAFT_KEY, 'edit in progress', -1)

    session.markUpdateStarted()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeDefined()
    expect(session.attachmentDraftKey()).toBe(EDIT_DRAFT_KEY)
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
    expect((await loadDraft(EDIT_DRAFT_KEY)).content).toBe('edit in progress')
  })

  // The contrast that makes the test above a real one: with no update in
  // flight, the SAME snapshot change drops the edit.
  it('drops the open edit when the owner changes and no update runs', async () => {
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
    saveDraft(EDIT_DRAFT_KEY, 'edit in progress', -1)

    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(session.attachmentDraftKey()).toBe(AGENT_ID)
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect((await loadDraft(EDIT_DRAFT_KEY)).content).toBe('')
  })

  // A failed update ends its in-flight state, so the next snapshot that shows
  // lost ownership drops the edit again. Without this the composer would hold
  // a stale edit until the panel unmounts.
  it('drops the open edit when the owner changes after an update failed', async () => {
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])

    const update = session.markUpdateStarted()
    session.markUpdateFailed(update!)
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
  })

  // Two starts of the same edit can overlap. The first one to fail must not
  // end the other: the worker can still rewrite the item for the second.
  it('keeps the edit\'s update in flight until every start of it finishes', async () => {
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])

    const first = session.markUpdateStarted()
    const second = session.markUpdateStarted()
    session.markUpdateFailed(first!)
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)

    session.markUpdateFailed(second!)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
  })

  // A repeated failure report must not leave a debt that a later start pays
  // off: that start would then read as no update in flight.
  it('does not let a repeated failure report cancel a later start', async () => {
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])

    const update = session.markUpdateStarted()
    session.markUpdateFailed(update!)
    session.markUpdateFailed(update!)
    session.markUpdateStarted()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
  })

  // The input leaving the queue is the other half of the same rule: the edit
  // survives an update in flight, and it goes when no update runs.
  it('keeps the open edit when the input leaves the queue while an update runs', async () => {
    const { session, setSnapshot } = await openOwnedEdit()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
    const empty = create(AgentInputQueueSnapshotSchema, { pauseReason: AgentInputQueuePauseReason.MANUAL, items: [] })

    session.markUpdateStarted()
    setSnapshot(empty)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeDefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)
  })

  // The composer can show a control request while an edit opens and closes, and the
  // normal draft waits behind both. An edit must write only into its own bucket.
  it('writes no attachments but its own across adopt, agent switch, ownership loss, and cancel', async () => {
    const ctrlKey = `${AGENT_ID}-ctrl-inst-1-q-0`
    const normal = testAttachment({ id: 'normal' })
    const ctrl = testAttachment({ id: 'ctrl' })
    setAttachments(AGENT_ID, [normal])
    setAttachments(ctrlKey, [ctrl])
    const expectOthersUntouched = () => {
      expect(getAttachments(AGENT_ID)).toEqual([normal])
      expect(getAttachments(ctrlKey)).toEqual([ctrl])
    }

    const [agentId, setAgentId] = createSignal(AGENT_ID)
    const [snapshot, setSnapshot] = createSignal(snapshotOwnedBy(CLIENT_ID))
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
      return disposeRoot
    })

    try {
      await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
      expectOthersUntouched()

      setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
      setAgentId('a2')
      await flushMicrotasks()
      expectOthersUntouched()
      expect(getAttachments(EDIT_DRAFT_KEY)).toHaveLength(1)

      setAgentId(AGENT_ID)
      setSnapshot(snapshotOwnedBy(''))
      await flushMicrotasks()
      expect(session.activeEditingInput()).toBeUndefined()
      expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
      expectOthersUntouched()

      const [item] = snapshotOwnedBy('').items
      session.loadQueueEdit(item!, false, false)
      setSnapshot(snapshotOwnedBy(CLIENT_ID))
      await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
      setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-2' })])
      session.clearQueueEditArtifacts(session.activeEditingInput()!)
      expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
      expectOthersUntouched()
    }
    finally {
      dispose()
    }
  })

  // The delete of a row reaches this for an input whose edit another panel, or another
  // agent's view, opened. Its bucket would stay in memory otherwise.
  it('drops the attachments of a queued input that it does not edit now', () => {
    const created = createHarness('')
    harness = created
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
    const [item] = snapshotOwnedBy('').items
    created.session.clearQueueEditArtifacts(item!)
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
  })
})

describe('createQueueEditSession pending text', () => {
  const disposals: (() => void)[] = []

  afterEach(() => {
    for (const dispose of disposals.splice(0))
      dispose()
    clearDraft(EDIT_DRAFT_KEY)
  })

  /** Mounts a session that adopts the owned edit, as a panel does after its mount. */
  async function adopt() {
    const created = createHarness()
    disposals.push(created.dispose)
    await vi.waitFor(() => expect(created.session.activeEditingInput()).toBeDefined())
    return created
  }

  it('gives the text of the edit once, and only for the document of the edit', async () => {
    const { session } = await adopt()
    for (const other of [null, AGENT_ID, `${AGENT_ID}-ctrl-r1`])
      expect(session.takePendingText(other), String(other)).toBeUndefined()
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBe(`full ${INPUT_ID}`)
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('does not give the text again to a new panel after the user emptied the edit', async () => {
    const first = await adopt()
    expect(first.session.takePendingText(EDIT_DRAFT_KEY)).toBe(`full ${INPUT_ID}`)
    // An empty text stores no draft, so the draft store cannot tell this from no edit.
    saveDraft(EDIT_DRAFT_KEY, '', -1)
    first.dispose()
    const second = await adopt()
    expect(second.session.takePendingText(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('gives the text to a new panel when the first one never opened the edit', async () => {
    const first = await adopt()
    first.dispose()
    const second = await adopt()
    expect(second.session.takePendingText(EDIT_DRAFT_KEY)).toBe(`full ${INPUT_ID}`)
  })

  it('gives the saved draft precedence over the text of the Worker after a page reload', async () => {
    saveDraft(EDIT_DRAFT_KEY, 'saved edit', -1)
    const { session } = await adopt()
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('gives the text and the attachments of the Worker again for a fresh edit', async () => {
    const { session, setSnapshot, dispose } = createHarness('')
    disposals.push(dispose)
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'stale' })])
    const [item] = snapshotOwnedBy('').items
    session.loadQueueEdit(item!, false, false)
    setSnapshot(snapshotOwnedBy(CLIENT_ID))
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBe(`full ${INPUT_ID}`)
  })

  it('forgets the text of an edit when the account data is deleted', async () => {
    const { session } = await adopt()
    await deleteAccountData(TEST_ACCOUNT)
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBeUndefined()
  })

  it('forgets the text of an edit that ended before an editor opened it', async () => {
    const { session, setSnapshot } = await adopt()
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    setSnapshot(snapshotOwnedBy(CLIENT_ID))
    // The fresh adoption asks the Worker again, so exactly one text waits.
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBe(`full ${INPUT_ID}`)
    expect(session.takePendingText(EDIT_DRAFT_KEY)).toBeUndefined()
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
    const { session, setSnapshot } = harness

    expect(session.markUpdateStarted()).toBeUndefined()

    const [item] = snapshotOwnedBy('').items
    session.loadQueueEdit(item!, false, false)
    setSnapshot(snapshotOwnedBy(CLIENT_ID))
    await vi.waitFor(() => expect(session.activeEditingInput()).toBeDefined())
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-1' })])
    setSnapshot(snapshotOwnedBy(''))
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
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
      return disposeRoot
    })
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(INPUT_ID))
    return {
      session,
      setAgentId,
      setFirstQueue,
      setSecondQueue,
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
    const { session, setAgentId, setSecondQueue } = await startOnFirstAgent(INPUT_ID)

    const update = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID)))
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID), [testAttachment({ id: 'edit-a2' })])

    session.markUpdateCompleted(update!)
    session.handleAfterSend()

    expect(session.activeEditingInput()?.id).toBe(INPUT_ID)
    expect(session.attachmentDraftKey()).toBe(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID))
    // The send still ended the update, so a lost lock drops the edit again.
    setSecondQueue(snapshotOwnedBy('', INPUT_ID))
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, INPUT_ID))).toEqual([])
  })

  // Both agents' updates run at once, and a1's finishes first. The worker
  // rewrites a2's item for a2's own update, and the rewrite carries no owner,
  // so a2's edit must survive until a2's update ends.
  it('keeps an overlapped update in flight until that update completes', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const secondEditKey = queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID)
    const { session, setAgentId, setSecondQueue } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    const second = session.markUpdateStarted()
    expect(second?.agentId).toBe(SECOND_AGENT_ID)
    setAttachments(secondEditKey, [testAttachment({ id: 'edit-a2' })])

    session.markUpdateCompleted(first!)
    session.handleAfterSend()
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)
    expect(getAttachments(secondEditKey)).toHaveLength(1)

    session.markUpdateCompleted(second!)
    session.handleAfterSend()

    expect(session.activeEditingInput()).toBeUndefined()
    // The send closed the edit; the ownership rule did not drop its bucket
    // (only the swap effect restored a2's normal attachments).
    expect(getAttachments(secondEditKey)).toHaveLength(1)
  })

  // The failure path of the same overlap: a1's update fails while a2's runs.
  it('keeps an overlapped update in flight when the other update fails', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setSecondQueue } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    const second = session.markUpdateStarted()
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID), [testAttachment({ id: 'edit-a2' })])

    session.markUpdateFailed(first!)
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID)

    // a2's own failure ends its update, so the lost lock drops the edit now.
    session.markUpdateFailed(second!)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID))).toEqual([])
  })

  // One send can settle two completed updates of the same edit. Both must end:
  // an update left in flight would hold the edit open after the worker
  // cleared its owner. The panel shows a2 while they settle, so the edit stays
  // open until the ownership rule reads a1's queue again.
  it('ends every completed update of an edit in one settle', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setFirstQueue, setSecondQueue } = await startOnFirstAgent(SECOND_INPUT_ID)
    setSecondQueue(snapshotOwnedBy('', SECOND_INPUT_ID))
    const first = session.markUpdateStarted()
    const second = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await flushMicrotasks()
    expect(session.activeEditingInput()).toBeUndefined()
    setAttachments(EDIT_DRAFT_KEY, [testAttachment({ id: 'edit-a1' })])

    session.markUpdateCompleted(first!)
    session.markUpdateCompleted(second!)
    session.handleAfterSend()
    // A successful update clears the item's owner on the worker.
    setFirstQueue(snapshotOwnedBy(''))
    setAgentId(AGENT_ID)
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(EDIT_DRAFT_KEY)).toEqual([])
  })

  // The other direction: a1's update says nothing about a2's item, so it must
  // not hold a2's edit open after another client took a2's lock.
  it('drops another agent\'s edit that lost its lock while an unrelated update runs', async () => {
    const SECOND_INPUT_ID = 'queued-a2'
    const { session, setAgentId, setSecondQueue } = await startOnFirstAgent(SECOND_INPUT_ID)
    const first = session.markUpdateStarted()
    setAgentId(SECOND_AGENT_ID)
    await vi.waitFor(() => expect(session.activeEditingInput()?.id).toBe(SECOND_INPUT_ID))
    setAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID), [testAttachment({ id: 'edit-a2' })])

    setSecondQueue(snapshotOwnedBy('client-b', SECOND_INPUT_ID))
    await flushMicrotasks()

    expect(session.activeEditingInput()).toBeUndefined()
    expect(getAttachments(queueEditDraftKey(SECOND_AGENT_ID, SECOND_INPUT_ID))).toEqual([])
    session.markUpdateFailed(first!)
  })
})
