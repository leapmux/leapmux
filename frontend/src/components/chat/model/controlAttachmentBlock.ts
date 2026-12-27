import type { UserMessageAttachment } from './row'
import { CONTROL_ANSWER_ATTACHMENT_HEADING } from '~/generated/contracts/control-answer'
import { getImageMimeType, isImageExtension } from '~/lib/fileType'
import { basename } from '~/lib/paths'

// The Worker saves each file that the user attaches to an answer, and it adds the
// paths to the end of the typed text under a heading for the agent. The agent and
// the stored answer hold that text. The user attached files and never wrote the
// list, so the browser shows the file names in its place.

/** One file that the user attached to an answer. The stored text always states its name. */
export interface AnswerAttachment extends UserMessageAttachment {
  filename: string
}

const HEADINGS = Object.values(CONTROL_ANSWER_ATTACHMENT_HEADING)
const PATH_ITEM = '- '

/** The file at `path`, which can be a path of a Windows Worker. */
function attachmentAt(path: string): AnswerAttachment {
  const filename = basename(path) || path
  return isImageExtension(filename)
    ? { filename, mimeType: getImageMimeType(filename) }
    : { filename }
}

/**
 * The typed text of an answer and the files that the Worker listed after it.
 *
 * The list must end the text and start a paragraph of its own, as the Worker writes
 * it. Any other text returns unchanged, with no files.
 */
export function splitControlAnswerText(text: string): { text: string, attachments: AnswerAttachment[] } {
  for (const heading of HEADINGS) {
    const start = text.lastIndexOf(`${heading}\n${PATH_ITEM}`)
    if (start < 0 || (start > 0 && !text.slice(0, start).endsWith('\n\n')))
      continue
    const items = text.slice(start + heading.length + 1).split('\n')
    if (!items.every(item => item.startsWith(PATH_ITEM) && item.length > PATH_ITEM.length))
      continue
    return {
      text: text.slice(0, start).replace(/\n\n$/, ''),
      attachments: items.map(item => attachmentAt(item.slice(PATH_ITEM.length))),
    }
  }
  return { text, attachments: [] }
}

/** `text` as a Markdown code span, whose fence is longer than each run of backticks in the text. */
function codeSpan(text: string): string {
  const longestRun = Math.max(0, ...(text.match(/`+/g) ?? []).map(run => run.length))
  const fence = '`'.repeat(longestRun + 1)
  const padding = text.startsWith('`') || text.endsWith('`')
    ? ' '
    : ''
  return `${fence}${padding}${text}${padding}${fence}`
}

/**
 * An answer as Markdown, for a row that shows several answers in one text: the typed
 * text, then the names of the attached files. A code span keeps a name such as
 * `__init__.py` exact.
 */
export function controlAnswerMarkdown(answer: string): string {
  const { text, attachments } = splitControlAnswerText(answer)
  const names = attachments.map(attachment => codeSpan(attachment.filename)).join(', ')
  return [text, names].filter(part => part !== '').join('\n\n')
}

/** An answer as plain text, for the result of a refused tool call: the typed text, then the names of the attached files. */
export function controlAnswerPlainText(answer: string): string {
  const { text, attachments } = splitControlAnswerText(answer)
  if (attachments.length === 0)
    return answer
  const label = attachments.length === 1
    ? 'Attached file'
    : 'Attached files'
  const names = `${label}: ${attachments.map(attachment => attachment.filename).join(', ')}`
  return text === ''
    ? names
    : `${text}\n\n${names}`
}
