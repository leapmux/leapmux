import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AttachmentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import { Code } from '@connectrpc/connect'
import { workerAgentInput } from '~/api/workerRpc'
import { AgentInputKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { ChannelError } from '~/lib/channelError'
import { randomUUID } from '~/lib/idGenerator'

/** An attachment of an `EnqueueAgentInputRequest`. */
export type AgentInputAttachment = MessageInitShape<typeof AttachmentSchema>

/**
 * How a message reaches its agent.
 *
 * - `queue`: the input queue delivers it as the composer's Send does: at once
 *   while the agent is idle, and after the running turn otherwise.
 * - `steer`: the same, and then the queue steers it into the running turn,
 *   when the Worker reports that it can (`can_steer`).
 */
export type AgentInputDeliveryMode = 'queue' | 'steer'

export interface SendAgentInputRequest {
  /** The agent that receives the message: the one the user chose, never the focused one. */
  agentId: string
  /** The Worker of that agent. */
  workerId: string
  message: string
  attachments?: readonly AgentInputAttachment[]
  mode: AgentInputDeliveryMode
  /**
   * The id of the input in the agent's queue. A caller that sends the same
   * message again after a failure passes the id of the first attempt: the
   * Worker accepts an exact replay of an input that it recorded, so a lost
   * answer never delivers the message twice. Absent selects a new id.
   */
  inputId?: string
  /** Ends the calls. The Worker can have the message nevertheless. */
  signal?: AbortSignal
}

export interface SendAgentInputResult {
  /** The id under which the agent's queue holds the message. */
  inputId: string
  /** The message joined the running turn. False: it waits in the queue, or the queue already delivered it. */
  steered: boolean
  /**
   * The queue holds the message, or the agent has it in its transcript. After
   * an exact replay, false means that somebody removed the message from the
   * queue before the agent read it.
   */
  held: boolean
  /**
   * Why the steer failed, when `mode` was `steer` and the Worker refused it.
   * The message still waits in the queue then, so it is not lost.
   */
  steerError?: unknown
}

/** The Worker answered a failed enqueue, so its queue does not hold the message. */
export function isRefusedInput(error: unknown): boolean {
  return error instanceof ChannelError && error.source === 'rpc' && [
    Code.InvalidArgument,
    Code.NotFound,
    Code.AlreadyExists,
    Code.PermissionDenied,
    Code.Unauthenticated,
    Code.FailedPrecondition,
    Code.ResourceExhausted,
    Code.OutOfRange,
    Code.Unimplemented,
    Code.Aborted,
  ].includes(error.code)
}

/**
 * Deliver a message to an agent that the composer does not write to: enqueue it
 * as a user message, and for `mode: 'steer'` steer it into the running turn when
 * the queued item reports `can_steer`.
 *
 * It has no retry of its own. A provider that refuses an attachment at dispatch
 * fails through the input queue, as an attachment from the composer does. A
 * failed enqueue rejects; a failed steer resolves with `steerError`, because the
 * enqueue that came before it already holds the message.
 */
export async function sendAgentInput(request: SendAgentInputRequest): Promise<SendAgentInputResult> {
  const { agentId, workerId } = request
  const inputId = request.inputId ?? randomUUID()
  const options = request.signal
    ? [{ signal: request.signal }]
    : []
  const enqueued = await workerAgentInput.enqueueAgentInput(workerId, {
    agentId,
    inputId,
    kind: AgentInputKind.USER_MESSAGE,
    text: request.message,
    attachments: [...request.attachments ?? []],
  }, ...options)
  const item = enqueued.snapshot?.items.find(queued => queued.id === inputId)
  const result = { inputId, steered: false, held: item !== undefined || enqueued.acceptedSeq > 0n }
  if (request.mode !== 'steer' || !item?.canSteer)
    return result
  try {
    await workerAgentInput.steerQueuedAgentInput(workerId, { agentId, inputId }, ...options)
    return { ...result, steered: true }
  }
  catch (steerError) {
    return { ...result, steerError }
  }
}
