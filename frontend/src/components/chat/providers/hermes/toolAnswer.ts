import type { McpContentItem } from '../../model/mcpToolCall'
import type { ImageResultSource } from '~/lib/imageBlocks'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { parseMcpContentItem } from '../../model/mcpToolCall'
import { hermesJsonObject } from './protocol'

/** The answer of one tool, read from the JSON text that Hermes sends. */
export interface HermesToolAnswer {
  /** The text as Hermes sent it. */
  text: string
  /** The object that the text holds, when it holds one. */
  value?: Record<string, unknown>
  /** The content items of an answer with images. */
  items: McpContentItem[]
  /** Hermes shortened the answer for its event, so the JSON of the tool is incomplete. */
  cut: boolean
}

/**
 * Hermes wraps an answer that is too long for an event as `{output, truncated}`, and
 * `output` is then the start of the JSON text. A command states an `output` too, and
 * never without its exit code or its status.
 */
function cutText(value: Record<string, unknown>): string | undefined {
  return value.truncated === true && typeof value.output === 'string' && !('exit_code' in value) && !('status' in value)
    ? value.output
    : undefined
}

/** One part of a model message. Hermes gives an image in the form of a chat completion. */
function contentItem(part: unknown): McpContentItem {
  const url = isObject(part) && part.type === 'image_url'
    ? pickString(pickObject(part, 'image_url'), 'url')
    : ''
  return parseMcpContentItem(url
    ? { type: 'image', url }
    : part)
}

export function hermesToolAnswer(content: unknown): HermesToolAnswer {
  const text = typeof content === 'string'
    ? content
    : content === undefined || content === null
      ? ''
      : JSON.stringify(content)
  const value = isObject(content)
    ? content
    : hermesJsonObject(text)
  if (!value)
    return { text, items: [], cut: false }
  const cut = cutText(value)
  if (cut !== undefined)
    return { text: cut, items: [], cut: true }
  const items = value._multimodal === true && Array.isArray(value.content)
    ? value.content.map(contentItem)
    : []
  return { text, value, items, cut: false }
}

export function hermesAnswerImages(answer: HermesToolAnswer): ImageResultSource[] {
  return answer.items.flatMap(item => item.type === 'image'
    ? [item.source]
    : [])
}

/** The words of a failed call: the user's version of the reason when Hermes has one. */
export function hermesFailureText(answer: HermesToolAnswer): string {
  return pickString(answer.value, 'user_summary')
    || pickString(answer.value, 'error')
    || pickString(answer.value, 'message')
    || answer.text
}
