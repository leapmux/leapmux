import type { MessageInitShape } from '@bufbuild/protobuf'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { BrowserPick } from '~/generated/proto/leapmux/v1/browser_pb'
import type { AttachmentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import { workerAgentInput } from '~/api/workerRpc'
import { pluginFor } from '~/components/chat/providers/registry'
import { AgentInputKind } from '~/generated/proto/leapmux/v1/agent_pb'
import { randomUUID } from '~/lib/idGenerator'

/**
 * A user's pick of an element, as a message to an agent.
 *
 * The Worker formats the pick once, as `BrowserPick.block`, and both this
 * message and `leapmux browser picks` carry that block unchanged. This
 * module formats nothing of the pick itself: it puts the user's note before
 * the block, attaches the crop where the agent's provider reads images, and
 * delivers the message through the agent's input queue.
 */

/** An attachment of an `EnqueueAgentInputRequest`. */
export type PickAttachment = MessageInitShape<typeof AttachmentSchema>

/**
 * How a pick reaches its agent.
 *
 * - `queue`: the input queue delivers it as the composer's Send does: at once
 *   while the agent is idle, and after the running turn otherwise.
 * - `steer`: the same, and then the queue steers it into the running turn,
 *   when the Worker reports that it can (`can_steer`).
 */
export type PickDeliveryMode = 'queue' | 'steer'

/**
 * The user message of a pick: the note, a blank line, then the pick's block.
 *
 * The note comes first, so a code fence in it cannot open around the block:
 * the block's own fence, which the Worker made longer than any run of
 * backticks in the page's text, opens after the note and closes the block. A
 * note that holds only white space is no note, and the message is the block
 * alone.
 */
export function formatPickMessage(pick: BrowserPick, note: string): string {
  const text = note.trim()
  return text
    ? `${text}\n\n${pick.block}`
    : pick.block
}

/** A ref as a part of a file name: the Worker's refs are `e<n>`, and anything else is replaced. */
function fileNamePart(ref: string): string {
  return ref.replace(/[^\w-]/g, '_') || 'element'
}

/**
 * The crop of a pick as an attachment, when the agent's provider declares
 * image attachments; otherwise none.
 *
 * The provider's plugin decides, through its `attachments.image`
 * capability, as it does for an image that the composer attaches. A provider
 * whose plugin no module registered, or one that states no capability,
 * receives no image: the block's last line tells the agent how to take one.
 */
export function pickAttachments(pick: BrowserPick, provider: AgentProvider | undefined): PickAttachment[] {
  if (pick.cropPng.length === 0)
    return []
  if (pluginFor(provider)?.configuration?.attachments?.image !== true)
    return []
  return [
    {
      filename: `pick-${fileNamePart(pick.ref)}.png`,
      mimeType: 'image/png',
      data: pick.cropPng,
    },
  ]
}

export interface SendPickRequest {
  /** The agent that receives the pick: the one the user chose, never the focused one. */
  agentId: string
  /** The Worker of that agent. */
  workerId: string
  /** The message; see `formatPickMessage`. */
  message: string
  attachments: readonly PickAttachment[]
  mode: PickDeliveryMode
  /**
   * The id of the input in the agent's queue. A caller that sends the same
   * message again after a failure passes the id of the first attempt: the
   * Worker accepts an exact replay of an input that it recorded, so a lost
   * answer never delivers the pick twice. Absent selects a new id.
   */
  inputId?: string
}

export interface SendPickResult {
  /** The id under which the agent's queue holds the pick. */
  inputId: string
  /** The pick joined the running turn. False: it waits in the queue, or the queue already delivered it. */
  steered: boolean
  /**
   * Why the steer failed, when `mode` was `steer` and the Worker refused it.
   * The pick still waits in the queue then, so it is not lost.
   */
  steerError?: unknown
}

/**
 * Deliver a pick to an agent: enqueue it as a user message, and for
 * `mode: 'steer'` steer it into the running turn when the queued item reports
 * `can_steer`.
 *
 * It has no retry of its own. A provider that refuses the image at dispatch
 * fails through the input queue, as an image from the composer does. A failed
 * enqueue rejects; a failed steer resolves with `steerError`, because the
 * enqueue that came before it already holds the pick.
 */
export async function sendPick(request: SendPickRequest): Promise<SendPickResult> {
  const inputId = request.inputId ?? randomUUID()
  const enqueued = await workerAgentInput.enqueueAgentInput(request.workerId, {
    agentId: request.agentId,
    inputId,
    kind: AgentInputKind.USER_MESSAGE,
    text: request.message,
    attachments: [...request.attachments],
  })
  if (request.mode !== 'steer')
    return { inputId, steered: false }
  const item = enqueued.snapshot?.items.find(queued => queued.id === inputId)
  if (!item?.canSteer)
    return { inputId, steered: false }
  try {
    await workerAgentInput.steerQueuedAgentInput(request.workerId, {
      agentId: request.agentId,
      inputId,
    })
    return { inputId, steered: true }
  }
  catch (steerError) {
    return { inputId, steered: false, steerError }
  }
}
