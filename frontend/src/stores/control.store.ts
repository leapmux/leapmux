import type { ControlPayloadFault, ControlPrompt } from '~/components/chat/model/controlPrompt'
import type { ControlEditorRole } from '~/components/chat/model/controlPromptWire'
import type { AgentControlCancelRequest, AgentControlRequest, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createStore, produce } from 'solid-js/store'
import { clearAttachments, clearAttachmentsWithPrefix, controlDraftKeyPrefix } from '~/components/chat/attachments'
import { controlPayloadIsObject } from '~/components/chat/model/controlPrompt'
import { controlEditorRoleFromWire, controlPayloadFaultFromWire, controlPromptFromWire } from '~/components/chat/model/controlPromptWire'
import { ControlResponseState } from '~/generated/proto/leapmux/v1/agent_pb'
import { createLogger } from '~/lib/logger'

const log = createLogger('controlStore')
const TEXT_DECODER = new TextDecoder()

export interface ControlRequest {
  requestId: string
  agentId: string
  agentSessionId?: string
  /** The provider from the control event remains available before agent metadata loads. */
  agentProvider?: AgentProvider
  /**
   * What the request asks, as the Worker's provider package read it. The banner draws
   * this, and an answer is a decision about it (AnswerControl).
   */
  prompt: ControlPrompt
  /** What text in the composer means while this request waits. */
  editorRole: ControlEditorRole
  payload: Record<string, unknown>
  /**
   * Set when LeapMux could not read the bytes as a request of the agent's provider. When
   * the bytes are no JSON object, `payload` is empty. An `unrecognized` request is a JSON
   * object, so `payload` holds it. The request is still kept: a BLOCKING request makes
   * the agent wait for an answer, so dropping it leaves a turn that never ends and a
   * reader with no question. `originalPayload` holds what arrived.
   */
  payloadFault?: ControlPayloadFault
  /** Original provider bytes remain available for copying and inspection. */
  originalPayload?: Uint8Array
  /** The exact transcript message that supplies omitted display fields. */
  sourceSeq?: bigint
  /** The worker's delivery evidence for this request instance. */
  responseState?: ControlResponseState
  /** The worker's instance token. A response echoes it to identify the exact request. */
  claimToken?: string
  /**
   * True for a request that the agent does not wait for: the turn continues and the
   * question waits for a reader who returns later. Absent means a blocking request.
   */
  nonBlocking?: boolean
  /** Client epoch ms when this request entered the pending queue, for FIFO triage ordering. */
  receivedAt?: number
  /** Client tabInstanceId currently delivering a PENDING response (in-memory on Worker). */
  originClientId?: string
  /** True when the Worker omitted >64 KiB raw payload bytes from AgentControlsState. */
  payloadTruncated?: boolean
}

/**
 * Combine the request ID and worker token for drafts and response state.
 * Providers can reuse IDs. A new token keeps each instance separate.
 * A local request without a token uses its request ID.
 */
export function requestInstanceId(request: Pick<ControlRequest, 'requestId' | 'claimToken'>): string {
  return request.claimToken
    ? `${request.requestId}:${request.claimToken}`
    : request.requestId
}

/**
 * The key that stores the draft of an answer to `request`: its editor text and its files.
 * A question has one draft for each `page`, and any other prompt has one draft.
 *
 * The key holds the request INSTANCE, so a re-ask that reuses the ID opens an empty editor,
 * and not the text that the user typed for the instance that went away.
 */
export function controlDraftKey(agentId: string, request: Pick<ControlRequest, 'requestId' | 'claimToken'>, page?: number): string {
  const key = `${controlDraftKeyPrefix(agentId)}${requestInstanceId(request)}`
  return page === undefined
    ? key
    : `${key}-q-${page}`
}

/** Forgets the files that the user attached to the answer of one request, on every page. */
function forgetAnswerAttachments(agentId: string, request: ControlRequest): void {
  const key = controlDraftKey(agentId, request)
  clearAttachments(key)
  // The page suffix is necessary: the instance `r1` is also a prefix of the instance `r10`.
  clearAttachmentsWithPrefix(`${key}-q-`)
}

/**
 * The one rule for which request the composer shows: the head when it is blocking,
 * or when it is non-blocking and the reader opened the questions. The store keeps
 * every blocking request before every non-blocking one, so the head is blocking
 * whenever a blocking request exists.
 */
export function shownControlRequest(requests: readonly ControlRequest[], questionsOpen: boolean): ControlRequest | null {
  const head = requests[0]
  if (!head)
    return null
  if (!head.nonBlocking)
    return head
  return questionsOpen ? head : null
}

/**
 * The one rule for which requests count as waiting questions: a question is a
 * non-blocking request. The agent does not wait for it, so it waits for the
 * reader to open it.
 */
export function pendingQuestionCount(requests: readonly ControlRequest[]): number {
  return requests.filter(request => request.nonBlocking).length
}

/**
 * The pending non-blocking question requests shown together as one group when
 * the reader opened the agent's questions and no blocking request is ahead.
 *
 * Returns an empty list when questions are closed, when a blocking request is
 * ahead, or when the head request cannot be grouped (for example a payload
 * fault or a delivered response awaiting recording, which stays shown alone).
 */
export function shownQuestionGroup(requests: readonly ControlRequest[], questionsOpen: boolean): ControlRequest[] {
  if (!questionsOpen)
    return []
  const head = requests[0]
  if (!head || !head.nonBlocking || head.payloadFault || head.prompt.kind !== 'question' || head.prompt.questions.length === 0)
    return []
  if (head.responseState === ControlResponseState.DELIVERED || head.responseState === ControlResponseState.UNCERTAIN)
    return []
  const sessionId = head.agentSessionId ?? ''
  return requests.filter(
    request => request.nonBlocking
      && !request.payloadFault
      && request.prompt.kind === 'question'
      && request.prompt.questions.length > 0
      && (request.agentSessionId ?? '') === sessionId
      && request.responseState !== ControlResponseState.DELIVERED
      && request.responseState !== ControlResponseState.UNCERTAIN,
  )
}

interface ControlStoreState {
  pendingByAgent: Record<string, ControlRequest[]>
  questionsOpenByAgent: Record<string, boolean>
}

function mergeResponseState(current: ControlResponseState | undefined, next: ControlResponseState): ControlResponseState {
  // A late announcement cannot undo confirmed delivery or reopen uncertain delivery.
  if (current === ControlResponseState.DELIVERED
    && next !== ControlResponseState.COMPLETED && next !== ControlResponseState.CANCELED) {
    return current
  }
  if (current === ControlResponseState.UNCERTAIN
    && next !== ControlResponseState.DELIVERED && next !== ControlResponseState.COMPLETED && next !== ControlResponseState.CANCELED) {
    return current
  }
  return next
}

// Canonical JSON with sorted object keys, used as a payload fingerprint for
// dedup. The control-request payloads are JSON-decoded from the wire, so
// `undefined`/functions/symbols cannot appear and `JSON.stringify` always
// returns a string.
function canonicalJSON(value: unknown): string {
  if (value === null || typeof value !== 'object')
    return JSON.stringify(value)

  if (Array.isArray(value)) {
    return `[${value.map(item => (item === undefined
      ? 'null'
      : canonicalJSON(item))).join(',')}]`
  }

  const obj = value as Record<string, unknown>
  return `{${Object.keys(obj).filter(key => obj[key] !== undefined).sort().map(key => `${JSON.stringify(key)}:${canonicalJSON(obj[key])}`).join(',')}}`
}

function equalBytes(a: Uint8Array | undefined, b: Uint8Array | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b || a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}

function decodeWireControlRequest(agentId: string, cr: AgentControlRequest): Omit<ControlRequest, 'receivedAt'> {
  const payloadFault = controlPayloadFaultFromWire(cr.prompt)
  let payload: Record<string, unknown> = {}
  if (!cr.payloadTruncated && cr.payload.length > 0 && controlPayloadIsObject(payloadFault)) {
    try {
      const parsed = JSON.parse(TEXT_DECODER.decode(cr.payload)) as unknown
      if (parsed !== null && typeof parsed === 'object' && !Array.isArray(parsed))
        payload = parsed as Record<string, unknown>
    }
    catch (err) {
      log.warn('Keeping a control request whose payload the Worker read but the browser cannot decode', { agentId, requestId: cr.requestId, err })
    }
  }
  const responseState = cr.responseState
  return {
    requestId: cr.requestId,
    agentId,
    agentSessionId: cr.agentSessionId,
    prompt: controlPromptFromWire(cr.prompt),
    editorRole: controlEditorRoleFromWire(cr.prompt),
    payload,
    ...(payloadFault
      ? { payloadFault }
      : {}),
    ...(cr.payloadTruncated
      ? { payloadTruncated: true }
      : {
          originalPayload: cr.payload.slice(),
        }),
    agentProvider: cr.agentProvider,
    claimToken: cr.claimToken,
    sourceSeq: cr.sourceSeq,
    responseState,
    ...(responseState === ControlResponseState.PENDING && cr.originClientId
      ? { originClientId: cr.originClientId }
      : {}),
    ...(cr.nonBlocking
      ? { nonBlocking: true }
      : {}),
  }
}

export function createControlStore() {
  const [state, setState] = createStore<ControlStoreState>({
    pendingByAgent: {},
    questionsOpenByAgent: {},
  })

  // Keep completed and canceled instances distinct. A late delivery receipt can restore a canceled prompt for recording.
  const removedInstances = new Map<string, ControlResponseState>()
  const MAX_REMOVED = 100

  function removalKey(agentId: string, requestId: string, claimToken: string | undefined, payloadFp: string): string {
    // The `t:` / `p:` discriminator keeps a token-keyed entry from ever colliding with a
    // fingerprint-keyed one for the same (agent, request_id).
    return claimToken
      ? `${agentId}:${requestId}:t:${claimToken}`
      : `${agentId}:${requestId}:p:${payloadFp}`
  }

  function rememberRemoval(key: string, state: ControlResponseState) {
    // delete-then-add bumps the entry to the most-recent insertion slot so
    // re-responding to the same key does not age it out prematurely.
    removedInstances.delete(key)
    removedInstances.set(key, state)
    while (removedInstances.size > MAX_REMOVED) {
      const oldest = removedInstances.keys().next().value
      if (oldest === undefined)
        break
      removedInstances.delete(oldest)
    }
  }

  function removeRequest(agentId: string, requestId: string, claimToken: string | undefined, responseState: ControlResponseState) {
    let removed: ControlRequest | undefined
    retireRequests(agentId, () => setState(produce((s) => {
      const list = s.pendingByAgent[agentId]
      const index = list?.findIndex(request => request.requestId === requestId && (request.claimToken ?? '') === (claimToken ?? '')) ?? -1
      if (index < 0 || !list)
        return
      removed = list[index]
      list.splice(index, 1)
    })))
    if (removed || claimToken) {
      const key = removalKey(agentId, requestId, claimToken, removed
        ? canonicalJSON(removed.payload)
        : '')
      if (removedInstances.get(key) !== ControlResponseState.COMPLETED)
        rememberRemoval(key, responseState)
    }
  }

  /**
   * Runs `write`, which can drop requests of `agentId`, and then ends what belonged to each
   * request that left: the files that the user attached to its answer, and the open
   * questions of the agent when none waits any more.
   *
   * Every write that can drop a request goes through this. A request ends in many ways, such
   * as an answer from another window, an interrupt, or the end of the process, and the
   * composer takes part in only one of them.
   */
  function retireRequests(agentId: string, write: () => void) {
    // A copy, because `write` can change the list in place.
    const before = [...(state.pendingByAgent[agentId] ?? [])]
    write()
    const remaining = new Set((state.pendingByAgent[agentId] ?? []).map(requestInstanceId))
    for (const request of before) {
      if (!remaining.has(requestInstanceId(request)))
        forgetAnswerAttachments(agentId, request)
    }
    closeQuestionsWithoutOne(agentId)
  }

  /**
   * Close the questions of one agent when none waits any more, so a later question
   * never opens by itself.
   */
  function closeQuestionsWithoutOne(agentId: string) {
    if (state.questionsOpenByAgent[agentId] && pendingQuestionCount(state.pendingByAgent[agentId] ?? []) === 0)
      setState('questionsOpenByAgent', agentId, false)
  }

  return {
    state,

    addRequest(agentId: string, request: ControlRequest) {
      const fp = canonicalJSON(request.payload)
      const key = removalKey(agentId, request.requestId, request.claimToken, fp)
      const previous = removedInstances.get(key)
      if (previous !== undefined && !(previous === ControlResponseState.CANCELED && request.responseState === ControlResponseState.DELIVERED))
        return
      removedInstances.delete(key)
      setState(produce((s) => {
        const list = s.pendingByAgent[agentId] ??= []
        const existing = list.find(r => r.requestId === request.requestId && (r.agentSessionId ?? '') === (request.agentSessionId ?? '') && r.claimToken === request.claimToken && canonicalJSON(r.payload) === fp)
        if (existing) {
          if (request.responseState !== undefined)
            existing.responseState = mergeResponseState(existing.responseState, request.responseState)
          if (request.originClientId !== undefined) {
            if (existing.responseState === ControlResponseState.PENDING && request.originClientId)
              existing.originClientId = request.originClientId
            else
              delete existing.originClientId
          }
          if (request.payloadTruncated !== undefined)
            existing.payloadTruncated = request.payloadTruncated
          if (existing.originalPayload === undefined && request.originalPayload !== undefined)
            existing.originalPayload = request.originalPayload.slice()
          if (existing.agentProvider === undefined && request.agentProvider !== undefined)
            existing.agentProvider = request.agentProvider
          if (!existing.sourceSeq && request.sourceSeq && request.sourceSeq > 0n)
            existing.sourceSeq = request.sourceSeq
          // A merge can only set the flag, never clear it.
          if (request.nonBlocking && !existing.nonBlocking) {
            existing.nonBlocking = true
            // The entry leaves the blocking group behind: move it to the
            // non-blocking group at the end of the list.
            list.splice(list.indexOf(existing), 1)
            list.push(existing)
          }
          return
        }
        const entry = {
          ...request,
          receivedAt: request.receivedAt ?? Date.now(),
          ...(request.originalPayload !== undefined
            ? {
                originalPayload: request.originalPayload.slice(),
              }
            : {}),
        }
        if (request.nonBlocking) {
          list.push(entry)
          return
        }
        // A blocking request joins the blocking group before the first
        // non-blocking entry, so every blocking request precedes every
        // non-blocking one and each group keeps its arrival order.
        const firstNonBlocking = list.findIndex(r => r.nonBlocking)
        if (firstNonBlocking < 0)
          list.push(entry)
        else
          list.splice(firstNonBlocking, 0, entry)
      }))
    },

    /**
     * Replace-by-key reconciliation of an agent's active control requests from
     * an authoritative Option 1b `AgentControlsState` snapshot.
     *
     * Surviving requests keep their store object identity (so reactive memos
     * keyed on the active request instance do not reset local answer drafts or
     * in-flight submission state) and their original `receivedAt` timestamp.
     */
    reconcileAgentControls(
      agentId: string,
      wireRequests: readonly AgentControlRequest[],
    ) {
      const activeWire = new Map<string, Omit<ControlRequest, 'receivedAt'>>()
      for (const cr of wireRequests) {
        if (cr.responseState === ControlResponseState.COMPLETED || cr.responseState === ControlResponseState.CANCELED)
          continue
        const decoded = decodeWireControlRequest(agentId, cr)
        const fp = canonicalJSON(decoded.payload)
        const remKey = removalKey(agentId, decoded.requestId, decoded.claimToken || undefined, fp)
        const previousRemoval = removedInstances.get(remKey)
        if (previousRemoval !== undefined) {
          if (previousRemoval === ControlResponseState.CANCELED && decoded.responseState === ControlResponseState.DELIVERED)
            removedInstances.delete(remKey)
          else
            continue
        }
        const instanceId = requestInstanceId(cr)
        if (!activeWire.has(instanceId))
          activeWire.set(instanceId, decoded)
      }

      const now = Date.now()
      retireRequests(agentId, () => setState(produce((s) => {
        const prevList = s.pendingByAgent[agentId]
        if (activeWire.size === 0) {
          if (prevList !== undefined)
            delete s.pendingByAgent[agentId]
          return
        }

        const existingByKey = new Map<string, { entry: ControlRequest, index: number }>()
        if (prevList) {
          prevList.forEach((entry, index) => {
            existingByKey.set(requestInstanceId(entry), { entry, index })
          })
        }

        const survivingBlocking: Array<{ entry: ControlRequest, index: number }> = []
        const newBlocking: ControlRequest[] = []
        const survivingNonBlocking: Array<{ entry: ControlRequest, index: number }> = []
        const newNonBlocking: ControlRequest[] = []

        for (const [instanceId, incoming] of activeWire) {
          const prev = existingByKey.get(instanceId)
          if (prev) {
            const { entry, index } = prev
            const mergedState = incoming.responseState !== undefined
              ? mergeResponseState(entry.responseState, incoming.responseState)
              : entry.responseState
            if (mergedState !== undefined)
              entry.responseState = mergedState
            if (mergedState === ControlResponseState.PENDING && incoming.originClientId)
              entry.originClientId = incoming.originClientId
            else
              delete entry.originClientId
            if (canonicalJSON(entry.prompt) !== canonicalJSON(incoming.prompt))
              entry.prompt = incoming.prompt
            if (entry.editorRole !== incoming.editorRole)
              entry.editorRole = incoming.editorRole
            if (entry.payloadFault !== incoming.payloadFault) {
              if (incoming.payloadFault !== undefined)
                entry.payloadFault = incoming.payloadFault
              else
                delete entry.payloadFault
            }
            if (incoming.payloadTruncated) {
              entry.payloadTruncated = true
            }
            else {
              delete entry.payloadTruncated
              const bytesEqual = equalBytes(entry.originalPayload, incoming.originalPayload)
              if (!bytesEqual) {
                if (incoming.originalPayload !== undefined)
                  entry.originalPayload = incoming.originalPayload
                if (canonicalJSON(entry.payload) !== canonicalJSON(incoming.payload))
                  entry.payload = incoming.payload
              }
            }
            if (incoming.agentSessionId)
              entry.agentSessionId = incoming.agentSessionId
            if (incoming.agentProvider !== undefined)
              entry.agentProvider = incoming.agentProvider
            if (incoming.sourceSeq && incoming.sourceSeq > 0n)
              entry.sourceSeq = incoming.sourceSeq
            if (incoming.nonBlocking)
              entry.nonBlocking = true
            else
              delete entry.nonBlocking

            if (entry.nonBlocking)
              survivingNonBlocking.push({ entry, index })
            else
              survivingBlocking.push({ entry, index })
          }
          else {
            const created: ControlRequest = {
              ...incoming,
              receivedAt: now,
            }
            if (created.nonBlocking)
              newNonBlocking.push(created)
            else
              newBlocking.push(created)
          }
        }

        survivingBlocking.sort((a, b) => a.index - b.index)
        survivingNonBlocking.sort((a, b) => a.index - b.index)

        const nextList = [
          ...survivingBlocking.map(item => item.entry),
          ...newBlocking,
          ...survivingNonBlocking.map(item => item.entry),
          ...newNonBlocking,
        ]
        if (
          prevList
          && prevList.length === nextList.length
          && prevList.every((item, idx) => item === nextList[idx])
        ) {
          return
        }
        s.pendingByAgent[agentId] = nextList
      })))
    },

    /**
     * Retire a `DELIVERED` control request card once the `FULL` stream renders
     * its persisted `LANDMARK_KIND_CONTROL_RESPONSE` row. Never retires a
     * non-`DELIVERED` active request or a mismatched `claimToken`.
     */
    retireDeliveredRequest(agentId: string, requestId: string, claimToken?: string) {
      const matching = state.pendingByAgent[agentId]?.find(
        request => request.requestId === requestId && (request.claimToken ?? '') === (claimToken ?? ''),
      )
      if (matching?.responseState !== ControlResponseState.DELIVERED)
        return
      removeRequest(agentId, requestId, matching.claimToken, ControlResponseState.COMPLETED)
    },

    setResponseState(request: ControlRequest, responseState: ControlResponseState) {
      setState(produce((s) => {
        const existing = s.pendingByAgent[request.agentId]?.find(item => item.requestId === request.requestId && item.claimToken === request.claimToken)
        if (existing) {
          existing.responseState = mergeResponseState(existing.responseState, responseState)
          if (existing.responseState !== ControlResponseState.PENDING)
            delete existing.originClientId
        }
      }))
    },

    removeRequest(agentId: string, requestId: string, claimToken?: string) {
      removeRequest(agentId, requestId, claimToken, ControlResponseState.COMPLETED)
    },

    /** Cancel the provider prompt without discarding a delivered response that still needs recording. */
    cancelRequest(agentId: string, event: Pick<AgentControlCancelRequest, 'requestId' | 'claimToken' | 'responseState'>) {
      let retainForRecording = false
      setState(produce((s) => {
        const request = s.pendingByAgent[agentId]?.find(request => request.requestId === event.requestId && request.claimToken === event.claimToken)
        retainForRecording = event.responseState !== ControlResponseState.COMPLETED
          && (event.responseState === ControlResponseState.DELIVERED || request?.responseState === ControlResponseState.DELIVERED)
        if (retainForRecording && request)
          request.responseState = ControlResponseState.DELIVERED
      }))
      if (retainForRecording)
        return
      removeRequest(agentId, event.requestId, event.claimToken, event.responseState === ControlResponseState.COMPLETED
        ? ControlResponseState.COMPLETED
        : ControlResponseState.CANCELED)
    },

    clearProviderRequests(agentId: string) {
      // A delivered request can still need recording, and a non-blocking
      // question belongs to the conversation: both outlive their provider.
      retireRequests(agentId, () => setState('pendingByAgent', agentId, (state.pendingByAgent[agentId] ?? []).filter(request => request.responseState === ControlResponseState.DELIVERED || request.nonBlocking)))
    },

    getRequests(agentId: string): ControlRequest[] {
      return state.pendingByAgent[agentId] ?? []
    },

    /** Whether the reader opened this agent's questions. */
    questionsOpen(agentId: string): boolean {
      return state.questionsOpenByAgent[agentId] ?? false
    },

    /**
     * Open or close this agent's questions. A call that opens them while no
     * question waits does nothing. Otherwise the flag would stay set, and the
     * next question would take over the composer when it arrives. A click on
     * the banner can race the removal of the last question, so the store
     * checks here.
     */
    setQuestionsOpen(agentId: string, open: boolean) {
      if (open && pendingQuestionCount(state.pendingByAgent[agentId] ?? []) === 0)
        return
      setState('questionsOpenByAgent', agentId, open)
    },

    /** The request the composer shows right now, if any. */
    shownRequest(agentId: string): ControlRequest | null {
      return shownControlRequest(state.pendingByAgent[agentId] ?? [], state.questionsOpenByAgent[agentId] ?? false)
    },

    /** The grouped non-blocking questions the composer shows right now, if any. */
    shownQuestionGroup(agentId: string): ControlRequest[] {
      return shownQuestionGroup(state.pendingByAgent[agentId] ?? [], state.questionsOpenByAgent[agentId] ?? false)
    },

    clearAgent(agentId: string) {
      retireRequests(agentId, () => setState(produce((s) => {
        delete s.pendingByAgent[agentId]
      })))
    },

    clearAll() {
      // `produce`, not `setState('pendingByAgent', {})`: a store write MERGES
      // the object it is given, so an empty one changes nothing at all (the
      // same hazard `DirectoryTree.tsx` documents). A draft assignment replaces
      // each map wholesale.
      setState(produce((s) => {
        s.pendingByAgent = {}
        s.questionsOpenByAgent = {}
      }))
    },
  }
}
