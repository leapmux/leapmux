import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatChatQuote, formatFileMention } from './quoteUtils'

type CommentLines = Pick<ReviewDraftComment, 'startLine' | 'endLine' | 'side'>

/** Where a comment points inside its file: `line 218`, or `lines 3-4 (old version)`. */
export function reviewCommentLines({ startLine, endLine, side }: CommentLines): string {
  const lines = startLine === endLine
    ? `line ${startLine}`
    : `lines ${startLine}-${endLine}`
  return side === ReviewCommentSide.OLD
    ? `${lines} (old version)`
    : lines
}

/** By Unicode code point, as Go compares two strings. */
function compareText(a: string, b: string): number {
  if (a === b)
    return 0
  const left = Array.from(a, char => char.codePointAt(0)!)
  const right = Array.from(b, char => char.codePointAt(0)!)
  const differs = left.findIndex((char, index) => char !== right[index])
  return differs === -1
    ? -1
    : left[differs]! - (right[differs] ?? -1)
}

/** The order of a message: by path, then by line, and then by the time of writing. */
export function compareReviewComments(a: ReviewDraftComment, b: ReviewDraftComment): number {
  return compareText(a.filePath, b.filePath)
    || a.startLine - b.startLine
    || a.endLine - b.endLine
    || Number(a.createdAtMs - b.createdAtMs)
    || compareText(a.id, b.id)
}

/**
 * The message that sends the draft comments of a review to an agent. `leapmux git review send`
 * builds the same text (`reviewMessage` in git_review.go), and both pass
 * testdata/review_message_conformance.json.
 */
export function reviewMessage(branch: string, comments: readonly ReviewDraftComment[]): string {
  const parts = [`Review comments on the branch ${branch}:`]
  for (const comment of comments.toSorted(compareReviewComments)) {
    parts.push(`${formatFileMention(comment.filePath)}, ${reviewCommentLines(comment)}`)
    if (comment.quotedHunk)
      parts.push(formatChatQuote(comment.quotedHunk).slice(0, -2))
    parts.push(comment.body)
  }
  return parts.join('\n\n')
}

/**
 * The text of the lines `first` to `last` of a file, counted from 1, or undefined when the file does
 * not have them. A line loses its carriage return, as in `leapmux git review comment create`.
 */
export function quotedLines(file: Uint8Array, first: number, last: number): string | undefined {
  const lines = new TextDecoder('utf-8', { ignoreBOM: true }).decode(file).split('\n')
  // A line ends with a line feed, so nothing follows the last one.
  if (lines.at(-1) === '')
    lines.pop()
  if (first < 1 || last < first || last > lines.length)
    return undefined
  return lines.slice(first - 1, last).map(line => line.replace(/\r$/, '')).join('\n')
}
