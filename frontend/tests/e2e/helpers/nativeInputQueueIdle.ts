import type { AgentInputQueueSnapshot } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { WatchEventsRequestSchema, WatchEventsResponse, WatchEventsResponseSchema } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import type { ChannelStream } from '../../../src/lib/channel'
import type { AgentWatchServer } from './agentEventWatch'
import { WorkerAgentInputService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerWatchService } from '../../../src/generated/proto/leapmux/v1/watch_pb'
import { agentWatchRequest, readAgentWatchFrame } from './agentEventWatch'
import { getTestChannel } from './api'
import { withCleanup } from './cleanup'
import { WAIT_REPORT_MARGIN_MS } from './testDeadline'

/** The name of this watch in the shared refusal and frame messages. */
const WATCH_LABEL = 'input queue subscription'
const MAX_TIMER_DELAY_MS = 2_147_483_647

/**
 * Read the input queue of one agent from its Worker, once. A failed read throws its error, so a wait over this read
 * retries it inside `retryUntilPass` (`./retryUntilPass.ts`). A response with no snapshot, or with the snapshot of
 * another agent, throws, because it states no queue of the agent.
 */
export async function readNativeInputQueue(server: AgentWatchServer, agentId: string): Promise<AgentInputQueueSnapshot> {
  if (!agentId.trim())
    throw new Error('The input queue read requires an agent ID.')
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const response = await channel.callWorker(server.workerId, WorkerAgentInputService.method.listAgentInputQueue, { agentId })
  const snapshot = response.snapshot
  if (!snapshot)
    throw new Error(`The Worker sent no input queue snapshot for agent ${agentId}.`)
  return snapshot
}

/** Compare queue contents across reads while retaining the Worker boot and queue revision. */
export async function readNativeQueueState(server: AgentWatchServer, agentId: string) {
  const { observationSequence: _sequence, ...state } = await readNativeInputQueue(server, agentId)
  return state
}

/** Read authoritative input queue state for one acknowledged Worker subscription. */
export class NativeInputQueueIdleCollector {
  subscribed = false
  private latestSnapshot: AgentInputQueueSnapshot | undefined

  constructor(private readonly agentId: string) {
    if (!agentId.trim())
      throw new Error('The input queue subscription requires an agent ID.')
  }

  get idleSnapshot(): AgentInputQueueSnapshot | undefined {
    return this.subscribed && this.latestSnapshot?.activeTurn === false
      ? this.latestSnapshot
      : undefined
  }

  accept(response: WatchEventsResponse): void {
    const frame = readAgentWatchFrame(response, this.agentId, WATCH_LABEL)
    if (frame.kind === 'acknowledged') {
      this.subscribed = true
      return
    }
    if (frame.kind !== 'event')
      return
    const event = frame.event.event
    if (event.case !== 'inputQueueChanged')
      return
    const snapshot = event.value.snapshot
    if (!snapshot)
      throw new Error('The Worker input queue event has no queue snapshot.')
    if (this.latestSnapshot && snapshot.revision < this.latestSnapshot.revision)
      return
    // Derived item capabilities can change without a queue revision. Only the turn flag decides completion.
    if (this.latestSnapshot && snapshot.revision === this.latestSnapshot.revision && snapshot.activeTurn !== this.latestSnapshot.activeTurn)
      throw new Error('The Worker queue snapshot changed at the same revision.')
    this.latestSnapshot = snapshot
  }
}

/** Wait for acknowledged Worker state, with the existing whole-test deadline as a failure limit. */
export async function waitForNativeInputQueueIdle(
  server: AgentWatchServer,
  agentId: string,
  testDeadline: () => number | undefined,
): Promise<AgentInputQueueSnapshot> {
  const collector = new NativeInputQueueIdleCollector(agentId)
  const deadline = testDeadline()
  if (deadline === undefined || !Number.isSafeInteger(deadline))
    throw new Error('The input queue wait requires the current whole-test deadline.')
  const failureDeadline = deadline - WAIT_REPORT_MARGIN_MS
  if (failureDeadline <= Date.now())
    throw new Error('The whole-test deadline leaves no time for the input queue wait.')

  let watch: ChannelStream<typeof WatchEventsRequestSchema, typeof WatchEventsResponseSchema> | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let completed = false
  const completion = new Promise<AgentInputQueueSnapshot>((resolve, reject) => {
    const fail = (error: unknown): void => {
      if (completed)
        return
      completed = true
      reject(error)
    }
    const scheduleDeadline = (): void => {
      if (completed)
        return
      const remaining = failureDeadline - Date.now()
      if (remaining <= 0) {
        fail(new Error('The Worker input queue did not complete before the whole-test deadline.'))
        return
      }
      // Node caps timer delays. Recheck the same deadline when that cap expires.
      timer = setTimeout(scheduleDeadline, Math.min(remaining, MAX_TIMER_DELAY_MS))
    }
    const open = async (): Promise<void> => {
      const channel = await getTestChannel(server.hubUrl, server.adminToken)
      if (completed)
        return
      const channelId = await channel.getOrOpenChannel(server.workerId)
      if (completed)
        return
      watch = channel.stream(channelId, WorkerWatchService.method.watchEvents, agentWatchRequest(agentId))
      watch.onMessage((response) => {
        if (completed)
          return
        try {
          collector.accept(response)
          const snapshot = collector.idleSnapshot
          if (snapshot) {
            completed = true
            resolve(snapshot)
          }
        }
        catch (error) {
          fail(error)
        }
      })
      watch.onError(fail)
      watch.onEnd(() => fail(new Error('The Worker input queue subscription ended before completion.')))
    }
    scheduleDeadline()
    void open().catch(fail)
  })
  return withCleanup(() => completion, async () => {
    completed = true
    clearTimeout(timer)
    watch?.cancel()
  })
}
