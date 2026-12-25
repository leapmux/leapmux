import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { BrowserPick } from '~/generated/proto/leapmux/v1/browser_pb'
import type { AgentInputAttachment } from '~/lib/sendAgentInput'
import { pluginFor } from '~/components/chat/providers/registry'

/**
 * A user's pick of an element, as a message to an agent.
 *
 * The Worker formats the pick once, as `BrowserPick.block`, and both this
 * message and `leapmux browser picks` carry that block unchanged. This
 * module formats nothing of the pick itself: it puts the user's note before
 * the block, and attaches the crop where the agent's provider reads images.
 * `sendAgentInput` delivers the message.
 */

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
export function pickAttachments(pick: BrowserPick, provider: AgentProvider | undefined): AgentInputAttachment[] {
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
