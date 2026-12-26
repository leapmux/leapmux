import type { AgentInputEnqueueAttempt } from './agentInputEnqueueRetry'
import type { SteerRequest } from '~/components/chat/agentInputQueuePolicy'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AgentInputQueueSnapshot, QueuedAgentInput } from '~/generated/proto/leapmux/v1/agent_pb'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { createChatStore } from '~/stores/chat.store'
import type { AgentTab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { Code, ConnectError } from '@connectrpc/connect'
import { getOwner, onCleanup } from 'solid-js'
import { workerAgentInput } from '~/api/workerRpc'
import { queueRowAction } from '~/components/chat/agentInputQueuePolicy'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { AgentInputKind, AgentInputQueuePauseReason, AgentInputState } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChannelError } from '~/lib/channelError'
import { createAgentInputEnqueueRetry } from './agentInputEnqueueRetry'
import { applyRecoverySnapshot } from './agentInputRecoveryOperations'

const ENQUEUE_REFUSAL_CODES = new Set([
  Code.InvalidArgument,
  Code.NotFound,
  Code.AlreadyExists,
  Code.PermissionDenied,
  Code.ResourceExhausted,
  Code.FailedPrecondition,
  Code.OutOfRange,
  Code.Unauthenticated,
])

// These responses refuse admission. Internal and transport failures can leave
// the commit uncertain, so they retain the original input ID.
function isDefinitiveEnqueueRefusal(error: unknown): boolean {
  return ((error instanceof ChannelError && error.source === 'rpc') || error instanceof ConnectError)
    && ENQUEUE_REFUSAL_CODES.has(error.code)
}

/** The message that one composer send queued, and the agent that holds it. */
interface QueuedComposerInput {
  agentId: string
  inputId: string
}

function queueAttachmentsOf(attachments: readonly FileAttachment[]) {
  return attachments.map(attachment => ({
    filename: attachment.filename,
    mimeType: attachment.mimeType,
    data: attachment.data,
  }))
}

/**
 * The composer's queue commands, built once for the shell.
 *
 * `AgentEditorPanel` takes one callback for each command. Every callback sends
 * a Worker RPC, applies the snapshot that the response carries, and shows one
 * warning when the call fails. That work is a request layer, not a layout
 * decision, so it lives here and `TileRenderer` sends no Worker RPC of its own.
 *
 * The bag holds no per-mount state, so the shell builds it once beside the
 * other renderer-level helpers. The composer unmounts whenever a non-agent tab
 * has focus, and `enqueueRetry` must outlive that unmount.
 */
export function createAgentInputQueueOperations(deps: {
  /** The tab join. Each command resolves its Worker through this. */
  view: TabView
  /** The store that every response snapshot lands in. */
  store: ReturnType<typeof createAgentInputQueueStore>
  /** The Worker records each accepted input under its input ID in the transcript. */
  chatStore: Pick<ReturnType<typeof createChatStore>, 'subscribeStoredUserMessages'>
  /** This browser tab's identity. The edit commands claim the edit lock with it, so it must survive a reload. */
  clientId: () => string
  /** The agent that the composer writes to, or null when no agent tab is focused. */
  focusedAgentId: () => string | null
  /** Move the focused transcript to the live tail. */
  forceScrollToBottom: () => void
  /** Optional direct-input hook for auto-promoting `DELEGATED` agent tabs to `NORMAL`. */
  onDirectInput?: ((tab: AgentTab) => void) | undefined
}) {
  const notifyDirectInput = (agentId: string) => {
    const tab = deps.view.getAgentTab(agentId)
    if (tab)
      deps.onDirectInput?.(tab)
  }
  // Keep ambiguous enqueue attempts across editor unmounts. A user can switch
  // to a file and back while the unchanged draft still needs its original ID.
  const enqueueRetry = createAgentInputEnqueueRetry()
  // One input ID represents one delivery attempt, including across editor
  // remounts. Share its in-flight request so outcomes cannot disagree.
  const inFlightByInputId = new Map<string, { attempt: AgentInputEnqueueAttempt, promise: Promise<boolean> }>()
  const observeAcceptedInput = (agentId: string, inputId: string) => {
    const request = inFlightByInputId.get(inputId)
    if (request?.attempt.agentId === agentId)
      enqueueRetry.markAccepted(request.attempt)
    else
      enqueueRetry.observeAccepted(agentId, inputId)
  }
  const stopQueueObserver = deps.store.onApply((agentId, snapshot) => {
    for (const item of snapshot.items)
      observeAcceptedInput(agentId, item.id)
  })
  const stopTranscriptObserver = deps.chatStore.subscribeStoredUserMessages(({ agentId, messageId }) => observeAcceptedInput(agentId, messageId))
  if (getOwner()) {
    onCleanup(stopQueueObserver)
    onCleanup(stopTranscriptObserver)
  }
  /**
   * Run one queue RPC for `agentId` and apply the snapshot that it answers
   * with.
   *
   * Every queue command takes the agent beside the item: a queued item states
   * no agent, because the snapshot that holds it belongs to one. This function
   * resolves the Worker of that agent and puts the same agent into the
   * request, so the two cannot identify different agents. The Worker is read
   * at call time, before the RPC can yield to a tab switch.
   *
   * Every response of this family carries the whole queue, so the apply
   * belongs HERE rather than at each call site: a handler that forgets it
   * leaves the panel on a stale queue until the next broadcast arrives.
   */
  // The generated response types declare `snapshot?: ... | undefined` (proto
  // field presence), so the constraint must admit an explicit undefined too.
  const applyQueueRpc = async <R extends { agentId?: string }, T extends { snapshot?: AgentInputQueueSnapshot | undefined }>(
    agentId: string,
    rpc: (workerId: string, req: R) => Promise<T>,
    req: Omit<R, 'agentId'>,
  ): Promise<T> => {
    const workerId = deps.view.getAgentTab(agentId)?.workerId ?? ''
    const response = await rpc(workerId, { ...req, agentId } as R)
    deps.store.apply(agentId, response.snapshot)
    return response
  }
  const runQueueRpc = async <R extends { agentId?: string }, T extends { snapshot?: AgentInputQueueSnapshot | undefined }>(
    agentId: string,
    label: string,
    rpc: (workerId: string, req: R) => Promise<T>,
    req: Omit<R, 'agentId'>,
  ): Promise<T> => {
    try {
      return await applyQueueRpc(agentId, rpc, req)
    }
    catch (error) {
      showWarnToast(label, error)
      throw error
    }
  }
  // The one handler whose caller needs the response: the composer loads the
  // full text and the attachments of the input that it starts to edit. The
  // response object is handed through UNCHANGED -- the composer's edit session
  // keys off it, so no member is rebuilt or dropped here.
  const beginQueueEdit = (agentId: string, item: QueuedAgentInput, takeover: boolean) =>
    runQueueRpc(agentId, 'Failed to edit queued input', workerAgentInput.beginQueuedAgentInputEdit, {
      inputId: item.id,
      clientId: deps.clientId(),
      takeover,
    })
  /**
   * Save an open edit. `scheduledAt` is undefined to keep the stored schedule,
   * empty to clear it, or the new wire schedule. The parameter is required, so
   * a caller states which one it means.
   */
  const updateQueueItem = async (agentId: string, item: QueuedAgentInput, text: string, fileAttachments: FileAttachment[], scheduledAt: string | undefined) => {
    await runQueueRpc(agentId, 'Failed to save queued input', workerAgentInput.updateQueuedAgentInput, {
      inputId: item.id,
      clientId: deps.clientId(),
      expectedVersion: item.version,
      text,
      attachments: queueAttachmentsOf(fileAttachments),
      // An omitted `scheduled_at` keeps the stored schedule, and an empty one
      // clears it.
      ...(scheduledAt !== undefined
        ? { scheduledAt }
        : {}),
    })
  }
  const cancelQueueEdit = async (agentId: string, item: QueuedAgentInput) => {
    await runQueueRpc(agentId, 'Failed to cancel queued input edit', workerAgentInput.cancelQueuedAgentInputEdit, {
      inputId: item.id,
      clientId: deps.clientId(),
    })
  }
  const deleteQueueItem = async (agentId: string, item: QueuedAgentInput) => {
    await runQueueRpc(agentId, 'Failed to delete queued input', workerAgentInput.deleteQueuedAgentInput, { inputId: item.id })
  }
  const moveQueueItem = async (agentId: string, item: QueuedAgentInput, beforeInputId: string) => {
    await runQueueRpc(agentId, 'Failed to move queued input', workerAgentInput.moveQueuedAgentInput, { inputId: item.id, beforeInputId })
  }
  const retryQueueItem = async (agentId: string, item: QueuedAgentInput, confirmUncertain: boolean) => {
    notifyDirectInput(agentId)
    await runQueueRpc(agentId, 'Failed to retry queued input', workerAgentInput.retryQueuedAgentInput, { inputId: item.id, confirmDeliveryUncertain: confirmUncertain })
  }
  const steerQueueItem = async (agentId: string, item: QueuedAgentInput) => {
    notifyDirectInput(agentId)
    await runQueueRpc(agentId, 'Failed to steer queued input', workerAgentInput.steerQueuedAgentInput, { inputId: item.id })
  }
  // Preempt interrupts the running turn, or waits for the end of a compaction
  // first; the item itself is dispatched by the ordinary turn-end drain, so the
  // response still shows it queued.
  const preemptQueueItem = async (agentId: string, item: QueuedAgentInput) => {
    notifyDirectInput(agentId)
    await runQueueRpc(agentId, 'Failed to preempt queued input', workerAgentInput.preemptQueuedAgentInput, { inputId: item.id })
  }
  const setQueuePaused = async (agentId: string, paused: boolean) => {
    await runQueueRpc(agentId, 'Failed to change queue pause state', workerAgentInput.setAgentInputQueuePaused, { paused })
  }
  const advanceInputQueue = async (agentId: string): Promise<AgentInputQueueSnapshot | undefined> => {
    const workerId = deps.view.getAgentTab(agentId)?.workerId
    if (!workerId)
      return undefined
    notifyDirectInput(agentId)
    try {
      const { snapshot } = await workerAgentInput.advanceAgentInputQueue(workerId, { agentId })
      return deps.view.getAgentTab(agentId)?.workerId === workerId && applyRecoverySnapshot(deps.store, agentId, snapshot)
        ? snapshot
        : undefined
    }
    catch (error) {
      showWarnToast('Failed to advance input queue', error)
      throw error
    }
  }
  // The composer queues a user message. A control answer's typed reason reaches the
  // agent through AnswerControl, which the Worker queues itself.
  //
  // It answers the agent and the input ID of the message that the Worker took,
  // or undefined when nothing was sent.
  const enqueueComposerInput = async (content: string, fileAttachments: FileAttachment[] = [], scheduledAt = '', requirePendingAttempt = false): Promise<QueuedComposerInput | undefined> => {
    // Capture the destination before the request can yield to a tab switch.
    const initialAgentID = deps.focusedAgentId()
    if (!initialAgentID)
      return undefined
    const payload = {
      agentId: initialAgentID,
      kind: AgentInputKind.USER_MESSAGE,
      text: content,
      attachments: fileAttachments,
      scheduledAt,
    }
    // The hash of the payload runs off the main thread, and the request of an
    // attempt can settle in between. A call that started while that request was
    // in flight shares its outcome: `enqueueRetry` returns the attempt that was
    // pending when the call started, and this copy still holds its request.
    const inFlightAtCall = new Map(inFlightByInputId)
    const attempt = requirePendingAttempt
      ? await enqueueRetry.pendingAttemptFor(payload)
      : await enqueueRetry.attemptFor(payload)
    if (attempt === undefined)
      return undefined
    notifyDirectInput(initialAgentID)
    const { inputId } = attempt
    const queued = { agentId: initialAgentID, inputId }
    if (attempt.state === 'accepted')
      return queued
    const existing = inFlightByInputId.get(inputId) ?? inFlightAtCall.get(inputId)
    if (existing) {
      return await existing.promise
        ? queued
        : undefined
    }
    // Scroll before the RPC so a reader above the tail sees the sent message.
    deps.forceScrollToBottom()
    const request = (async () => {
      try {
        await applyQueueRpc(initialAgentID, workerAgentInput.enqueueAgentInput, {
          inputId,
          kind: payload.kind,
          text: content,
          attachments: queueAttachmentsOf(fileAttachments),
          scheduledAt,
        })
        enqueueRetry.markAccepted(attempt)
        return true
      }
      catch (error) {
        if (attempt.state === 'accepted')
          return true
        if (isDefinitiveEnqueueRefusal(error))
          enqueueRetry.markRefused(attempt)
        else
          enqueueRetry.markUncertain(attempt)
        showWarnToast('Failed to queue message', error)
        throw error
      }
      finally {
        inFlightByInputId.delete(inputId)
      }
    })()
    inFlightByInputId.set(inputId, { attempt, promise: request })
    return await request
      ? queued
      : undefined
  }
  const sendMessage = async (content: string, fileAttachments?: FileAttachment[], scheduledAt = '') => {
    await enqueueComposerInput(content, fileAttachments, scheduledAt)
  }
  /**
   * Queue a message and deliver it into the running turn at once, as the
   * queued row's own button does (see `queueRowAction`). The Worker moves the
   * message ahead of the messages that wait for the turn to end. An idle agent
   * takes the message as an ordinary send.
   *
   * `request` states who asked (see `SteerRequest`). A default steer only
   * steers, and says nothing when the agent cannot take the message, which
   * then waits as an ordinary send does. A requested one also preempts for an
   * agent that can only preempt, and says so when the message waits.
   *
   * A failed enqueue rejects, so the composer keeps the draft. A failed steer
   * or preemption resolves: the message is already queued, and a rejection
   * would keep a draft that a second send would queue twice.
   */
  const sendMessageNow = async (content: string, fileAttachments: FileAttachment[] | undefined, request: SteerRequest) => {
    const queued = await enqueueComposerInput(content, fileAttachments)
    if (!queued)
      return
    const { agentId, inputId } = queued
    const snapshot = deps.store.get(agentId)
    const item = snapshot?.items.find(candidate => candidate.id === inputId)
    // The agent already took the message, or the Worker delivers it now.
    if (!snapshot || !item || item.dispatchesNow || item.state !== AgentInputState.QUEUED)
      return
    const action = queueRowAction(deps.view.getAgentTab(agentId)?.queuedInputDispatch, item)
    if (request === 'default') {
      // A default steer stays silent: the message already waits as an
      // ordinary send, so a refusal (a turn that just ended) changes nothing.
      if (action === 'steer')
        await applyQueueRpc(agentId, workerAgentInput.steerQueuedAgentInput, { inputId: item.id }).catch(() => undefined)
      return
    }
    try {
      if (action === 'steer')
        await steerQueueItem(agentId, item)
      else if (action === 'preempt')
        await preemptQueueItem(agentId, item)
      else if (snapshot.pauseReason !== AgentInputQueuePauseReason.UNSPECIFIED)
        showInfoToast('The queue is paused, so the message waits in it.')
      else
        showInfoToast('The agent cannot take the message now, so it waits in the queue.')
    }
    catch {
      // runQueueRpc already showed the failure, and the message stays queued.
    }
  }
  /** Retry only an exact unanswered payload, preserving its input ID and schedule. */
  const retryPendingMessage = async (content: string, fileAttachments?: FileAttachment[], scheduledAt = '') =>
    await enqueueComposerInput(content, fileAttachments, scheduledAt, true) !== undefined

  return {
    beginQueueEdit,
    updateQueueItem,
    cancelQueueEdit,
    deleteQueueItem,
    moveQueueItem,
    retryQueueItem,
    steerQueueItem,
    preemptQueueItem,
    setQueuePaused,
    advanceInputQueue,
    sendMessage,
    sendMessageNow,
    retryPendingMessage,
  }
}
