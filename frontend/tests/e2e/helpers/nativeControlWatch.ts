import type { ControlPrompt } from '../../../src/components/chat/model/controlPrompt'
import type { AgentControlRequest } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { SemanticAgentRequestEnded, WatchSemanticEventsResponse } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import type { WorkerPrivateEvent } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import type { AgentWatchServer } from './agentEventWatch'
import { expect } from '@playwright/test'
import { controlPromptFromWire } from '../../../src/components/chat/model/controlPromptWire'
import { ControlResponseState } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { WorkerWatchService } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { WorkerPrivateService, WorkerStateDomain } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { isObject } from '../../../src/lib/jsonPick'
import { getTestChannel } from './api'

export interface NativeControlFrame {
  requestId: string
  payload: Record<string, unknown>
  /** What the Worker read from the payload, or undefined for a cancellation. */
  prompt?: ControlPrompt
  canceled?: boolean
  responseState: AgentControlRequest['responseState']
  claimToken?: string
}

/**
 * Decode one active `AgentControlRequest` from `AgentControlsState`.
 * Rejects a missing request ID or malformed JSON payload.
 */
export function nativeControlRequestFrame(request: AgentControlRequest): NativeControlFrame {
  try {
    if (!request.requestId)
      throw new Error('The native control frame has no request ID.')
    const parsed: unknown = JSON.parse(new TextDecoder().decode(request.payload))
    if (!isObject(parsed))
      throw new Error('The native control payload is not an object.')
    return {
      requestId: request.requestId,
      payload: parsed,
      prompt: controlPromptFromWire(request.prompt),
      responseState: request.responseState,
      ...(request.claimToken
        ? { claimToken: request.claimToken }
        : {}),
    }
  }
  catch (error) {
    throw new Error('The Worker sent an invalid native control frame.', { cause: error })
  }
}

/**
 * Decode one `SemanticAgentRequestEnded` fact from `WatchSemanticEvents`.
 * A completed or canceled request has no payload.
 */
export function nativeControlEndedFrame(ended: SemanticAgentRequestEnded, claimToken?: string): NativeControlFrame {
  if (!ended.requestId)
    throw new Error('The native control frame has no request ID.')
  return {
    requestId: ended.requestId,
    payload: {},
    canceled: true,
    responseState: ended.state,
    ...(claimToken
      ? { claimToken }
      : {}),
  }
}

/**
 * Collect native control requests from `WatchWorkerPrivateEvents` (`AgentControlsState`)
 * and control completion/cancellation endings from `WatchSemanticEvents`.
 */
export class NativeControlCollector {
  readonly items: NativeControlFrame[] = []
  privateReady = false
  semanticReady = false
  private failure: Error | undefined
  private readonly lastSeenState = new Map<string, string>()
  private readonly activeClaimByRequestId = new Map<string, string>()
  private readonly endedClaimByRequestId = new Map<string, string>()

  constructor(private readonly agentId: string) {
    if (!agentId.trim())
      throw new Error('The native control subscription requires an agent ID.')
  }

  get ready(): boolean {
    return this.privateReady && this.semanticReady
  }

  get error(): Error | undefined {
    return this.failure
  }

  acceptPrivate(event: WorkerPrivateEvent): void {
    if (this.failure)
      return
    try {
      if (event.payload.case !== 'stateUpdate')
        return
      const update = event.payload.value.update
      if (update.case === 'bootstrapComplete') {
        this.privateReady = true
        return
      }
      if (update.case !== 'agentControls' || update.value.agentId !== this.agentId)
        return
      for (const request of update.value.requests) {
        const claim = request.claimToken ?? ''
        const endedClaim = this.endedClaimByRequestId.get(request.requestId)
        if (endedClaim !== undefined) {
          const isStale = endedClaim !== ''
            ? endedClaim === claim
            : claim === '' && request.responseState !== ControlResponseState.READY
          if (isStale)
            continue
          this.endedClaimByRequestId.delete(request.requestId)
        }
        const stateKey = `${claim}\0${request.responseState}`
        if (this.lastSeenState.get(request.requestId) === stateKey)
          continue
        const frame = nativeControlRequestFrame(request)
        this.lastSeenState.set(request.requestId, stateKey)
        this.activeClaimByRequestId.set(request.requestId, claim)
        this.items.push(frame)
      }
    }
    catch (error) {
      this.fail(error)
    }
  }

  acceptSemantic(response: WatchSemanticEventsResponse): void {
    if (this.failure)
      return
    try {
      if (response.event.case === 'ready') {
        this.semanticReady = true
        return
      }
      if (response.event.case !== 'record')
        return
      const fact = response.event.value.fact?.event
      if (fact?.case !== 'agentRequestEnded')
        return
      const activeClaim = this.activeClaimByRequestId.get(fact.value.requestId)
      const frame = nativeControlEndedFrame(fact.value, activeClaim)
      if (activeClaim !== undefined) {
        this.endedClaimByRequestId.set(frame.requestId, activeClaim)
        this.activeClaimByRequestId.delete(frame.requestId)
      }
      this.lastSeenState.delete(frame.requestId)
      this.items.push(frame)
    }
    catch (error) {
      this.fail(error)
    }
  }

  fail(error: unknown): void {
    this.failure ??= error instanceof Error
      ? error
      : new Error(String(error))
  }

  assertHealthy(): void {
    if (this.failure)
      throw this.failure
  }
}

/**
 * Whether the Worker read a permission of the provider's own from this frame: a
 * permission that states what it asks about.
 *
 * The prompt for a payload that the provider does not recognize
 * (`agent.GenericPermissionPrompt` in Go) is a permission too, but it states nothing
 * beyond LeapMux's own Allow and Deny. A frame that reaches only that prompt proves no
 * native permission, so it does not count.
 */
export function readsProviderPermission(frame: NativeControlFrame): boolean {
  if (frame.prompt?.kind !== 'permission')
    return false
  const { title, reason, text, command, input } = frame.prompt.permission
  return Boolean(title || reason || text || command) || input !== undefined
}

/** Capture real provider controls before a native operation starts. */
export async function watchNativeControls(
  server: AgentWatchServer,
  agentId: string,
): Promise<{ controls: () => readonly NativeControlFrame[], cancel: () => void }> {
  const collector = new NativeControlCollector(agentId)
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const channelId = await channel.getOrOpenChannel(server.workerId)
  const privateStream = channel.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, {
    domains: [WorkerStateDomain.CONTROLS],
    agentIds: [agentId],
  })
  const semanticStream = (() => {
    try {
      return channel.stream(channelId, WorkerWatchService.method.watchSemanticEvents, {
        tab: { tabType: TabType.AGENT, tabId: agentId },
      })
    }
    catch (error) {
      privateStream.cancel()
      throw error
    }
  })()
  const cancelAll = () => {
    privateStream.cancel()
    semanticStream.cancel()
  }
  privateStream.onMessage(event => collector.acceptPrivate(event))
  privateStream.onError(error => collector.fail(error))
  privateStream.onEnd(() => collector.fail(new Error('The native control subscription ended before its assertion.')))
  semanticStream.onMessage(response => collector.acceptSemantic(response))
  semanticStream.onError(error => collector.fail(error))
  semanticStream.onEnd(() => collector.fail(new Error('The native control semantic stream ended before its assertion.')))
  try {
    await expect.poll(() => {
      collector.assertHealthy()
      return collector.ready
    }).toBe(true)
  }
  catch (error) {
    cancelAll()
    throw error
  }
  return {
    controls: () => {
      collector.assertHealthy()
      return collector.items
    },
    cancel: cancelAll,
  }
}
