import type { ChatRow } from '../../../model/row'
import { CODEX_ASYNC_QUESTION_INPUT, CODEX_CONTROL_TOOL } from '~/generated/contracts/codex-protocol'
import { isObject, pickString } from '~/lib/jsonPick'
import { getToolInput, getToolName } from '~/utils/controlResponse'
import { leapmuxUserRow } from '../../../leapmuxRows'
import { controlAnswerMarkdown } from '../../../model/controlAttachmentBlock'

function formatQuotedQuestion(title: string, answer: string): string {
  const question = title.split('\n').map(line => `> ${line.replace(/\r$/, '')}`).join('\n')
  return `${question}\n\n${answer}`
}

/** Format a question answer (or grouped question answers) from its stored question source. */
export function codexQuestionAnswerRow(payload: unknown, source: unknown): ChatRow | null {
  const row = leapmuxUserRow(payload)
  if (row?.kind !== 'user' || !isObject(source) || getToolName(source) !== CODEX_CONTROL_TOOL.AsyncQuestion)
    return row
  const input = getToolInput(source)
  const rawAnswers = input?.[CODEX_ASYNC_QUESTION_INPUT.Answers]
  if (Array.isArray(rawAnswers)) {
    const formatted: string[] = []
    for (const entry of rawAnswers) {
      if (!isObject(entry))
        continue
      const title = pickString(entry, CODEX_ASYNC_QUESTION_INPUT.Title, '')
      const answer = entry[CODEX_ASYNC_QUESTION_INPUT.Answer]
      if (!title.trim() || typeof answer !== 'string')
        continue
      formatted.push(formatQuotedQuestion(title, controlAnswerMarkdown(answer)))
    }
    if (formatted.length > 0) {
      return {
        ...row,
        text: formatted.join('\n\n'),
      }
    }
  }
  const title = pickString(input, CODEX_ASYNC_QUESTION_INPUT.Title, '')
  if (!title.trim())
    return row
  return {
    ...row,
    text: formatQuotedQuestion(title, row.text),
  }
}
