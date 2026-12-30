import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import {
  MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM,
  MAX_AGENT_INPUT_ITEM_BYTES,
} from '~/generated/contracts/agent-input'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatChatQuote, formatFileMention } from './quoteUtils'

export interface ReviewMessagePart {
  index: number
  count: number
}

/**
 * Reserves the worst-case " (part 9999/9999)" header suffix during chunk
 * partitioning so Go and TypeScript produce identical chunk boundaries.
 */
export const WORST_CASE_REVIEW_PART: ReviewMessagePart = {
  index: 9999,
  count: 9999,
}

const utf8Encoder = new TextEncoder()

function utf8ByteLength(text: string): number {
  return utf8Encoder.encode(text).byteLength
}

function formatLineRange(start: number, end: number): string {
  return start === end ? `${start}` : `${start}-${end}`
}

function formatLineSpec(start: number, end: number): string {
  return start === end ? `line ${start}` : `lines ${start}-${end}`
}

/**
 * Human-readable line or target specifier for one draft comment:
 * - `line 218` / `lines 3-4 (old version)` / `diff (old 10-12, new 10-14)`
 * - `v2, Section 3` for artifacts
 * - `message #12` for chat messages
 */
export function reviewCommentLines(comment: ReviewDraftComment): string {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff': {
      const a = target.value
      switch (a.side) {
        case ReviewCommentSide.OLD:
          return `${formatLineSpec(a.oldStartLine, a.oldEndLine)} (old version)`
        case ReviewCommentSide.BOTH:
          return `diff (old ${formatLineRange(a.oldStartLine, a.oldEndLine)}, new ${formatLineRange(a.newStartLine, a.newEndLine)})`
        default:
          return formatLineSpec(a.newStartLine, a.newEndLine)
      }
    }
    case 'fileLines':
      return formatLineSpec(target.value.startLine, target.value.endLine)
    case 'fileQuote': {
      const a = target.value
      if (a.startLine > 0)
        return formatLineSpec(a.startLine, Math.max(a.startLine, a.endLine))
      return ''
    }
    case 'artifact': {
      const a = target.value
      return a.elementLabel
        ? `v${a.artifactOrdinal}, ${a.elementLabel}`
        : `v${a.artifactOrdinal}`
    }
    case 'chatMessage':
      return `message #${target.value.messageSeq}`
    default:
      return ''
  }
}

/** Full location header line for one comment inside a compiled review message. */
export function reviewCommentLocation(comment: ReviewDraftComment): string {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
      return `${formatFileMention(target.value.filePath)}, ${reviewCommentLines(comment)}`
    case 'fileLines':
      return `${formatFileMention(target.value.filePath)}, ${reviewCommentLines(comment)}`
    case 'fileQuote': {
      const a = target.value
      const base = formatFileMention(a.filePath)
      if (a.startLine > 0)
        return `${base}, ${formatLineSpec(a.startLine, Math.max(a.startLine, a.endLine))}`
      return base
    }
    case 'artifact': {
      const a = target.value
      const base = `At ${a.artifactTitle} v${a.artifactOrdinal}`
      return a.elementLabel ? `${base}, ${a.elementLabel}` : base
    }
    case 'chatMessage':
      return `From ${target.value.agentTitle} (message #${target.value.messageSeq})`
    default:
      return ''
  }
}

/** By Unicode code point, as Go compares two strings with `strings.Compare`. */
export function compareText(a: string, b: string): number {
  if (a === b)
    return 0
  const left = Array.from(a, char => char.codePointAt(0)!)
  const right = Array.from(b, char => char.codePointAt(0)!)
  const differs = left.findIndex((char, index) => char !== right[index])
  return differs === -1
    ? -1
    : left[differs]! - (right[differs] ?? -1)
}

function compareBigInt(a: bigint, b: bigint): number {
  return a < b ? -1 : a > b ? 1 : 0
}

function anchorSortGroup(comment: ReviewDraftComment): number {
  switch (comment.anchor?.target.case) {
    case 'fileDiff':
    case 'fileLines':
    case 'fileQuote':
      return 0
    case 'artifact':
      return 1
    case 'chatMessage':
      return 2
    default:
      return 3
  }
}

function fileSortKey(comment: ReviewDraftComment): { path: string, start: number, end: number } {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff': {
      const a = target.value
      if (a.side === ReviewCommentSide.OLD || a.newStartLine === 0)
        return { path: a.filePath, start: a.oldStartLine, end: a.oldEndLine }
      return { path: a.filePath, start: a.newStartLine, end: a.newEndLine }
    }
    case 'fileLines':
      return { path: target.value.filePath, start: target.value.startLine, end: target.value.endLine }
    case 'fileQuote':
      return { path: target.value.filePath, start: target.value.startLine, end: target.value.endLine }
    default:
      return { path: '', start: 0, end: 0 }
  }
}

/** Canonical ordering matching Go `reviewmessage.CompareComments`. */
export function compareReviewComments(a: ReviewDraftComment, b: ReviewDraftComment): number {
  const groupA = anchorSortGroup(a)
  const groupB = anchorSortGroup(b)
  if (groupA !== groupB)
    return groupA - groupB

  switch (groupA) {
    case 0: {
      const keyA = fileSortKey(a)
      const keyB = fileSortKey(b)
      return compareText(keyA.path, keyB.path)
        || keyA.start - keyB.start
        || keyA.end - keyB.end
        || compareBigInt(a.createdAtMs, b.createdAtMs)
        || compareText(a.id, b.id)
    }
    case 1: {
      const artA = a.anchor?.target.case === 'artifact' ? a.anchor.target.value : undefined
      const artB = b.anchor?.target.case === 'artifact' ? b.anchor.target.value : undefined
      return compareText(artA?.artifactTitle ?? '', artB?.artifactTitle ?? '')
        || compareBigInt(artA?.artifactOrdinal ?? 0n, artB?.artifactOrdinal ?? 0n)
        || compareBigInt(a.createdAtMs, b.createdAtMs)
        || compareText(a.id, b.id)
    }
    case 2: {
      const chatA = a.anchor?.target.case === 'chatMessage' ? a.anchor.target.value : undefined
      const chatB = b.anchor?.target.case === 'chatMessage' ? b.anchor.target.value : undefined
      return compareText(chatA?.agentTitle ?? '', chatB?.agentTitle ?? '')
        || compareBigInt(chatA?.messageSeq ?? 0n, chatB?.messageSeq ?? 0n)
        || compareBigInt(a.createdAtMs, b.createdAtMs)
        || compareText(a.id, b.id)
    }
    default:
      return compareBigInt(a.createdAtMs, b.createdAtMs) || compareText(a.id, b.id)
  }
}

function sharedBranchName(comments: readonly ReviewDraftComment[]): string | undefined {
  if (comments.length === 0)
    return undefined
  const first = comments[0]!
  if (!first.repoRoot || !first.branchName)
    return undefined
  for (let i = 1; i < comments.length; i++) {
    if (comments[i]!.repoRoot !== first.repoRoot || comments[i]!.branchName !== first.branchName)
      return undefined
  }
  return first.branchName
}

function formatQuoteBlock(comment: ReviewDraftComment): string {
  if (!comment.quotedHunk)
    return ''
  const target = comment.anchor?.target
  if (target?.case === 'fileDiff' && target.value.side === ReviewCommentSide.BOTH) {
    return `> \`\`\`diff\n> ${comment.quotedHunk.replaceAll('\n', '\n> ')}\n> \`\`\``
  }
  return formatChatQuote(comment.quotedHunk).slice(0, -2)
}

/**
 * The message that sends draft comments to an agent. Go (`backend/internal/reviewmessage`)
 * builds the exact same text, and both pass `testdata/review_message_conformance.json`.
 */
export function reviewMessage(
  comments: readonly ReviewDraftComment[],
  part?: ReviewMessagePart,
): string {
  const sorted = comments.toSorted(compareReviewComments)
  const branch = sharedBranchName(sorted)
  const baseHeader = branch
    ? `Review comments on the branch ${branch}`
    : 'Review comments'
  const header = part && part.count > 1 && part.index >= 1
    ? `${baseHeader} (part ${part.index}/${part.count}):`
    : `${baseHeader}:`

  const parts = [header]
  for (const comment of sorted) {
    const loc = reviewCommentLocation(comment)
    if (loc)
      parts.push(loc)
    const quote = formatQuoteBlock(comment)
    if (quote)
      parts.push(quote)
    parts.push(comment.body)
    if (comment.attachments.length > 0) {
      parts.push(`Attachments: ${comment.attachments.map(att => att.filename).join(', ')}`)
    }
  }
  return parts.join('\n\n')
}

export function reviewCommentAttachmentBytes(comment: ReviewDraftComment): number {
  let total = 0
  for (const att of comment.attachments) {
    total += att.data.byteLength > 0 ? att.data.byteLength : Number(att.sizeBytes)
  }
  return total
}

/**
 * Partitions draft comments in canonical sorted order into ordered batches
 * satisfying the agent input item byte and attachment limits.
 */
export function partitionReviewCommentChunks(
  comments: readonly ReviewDraftComment[],
  maxBytes: number = MAX_AGENT_INPUT_ITEM_BYTES,
  maxAttachments: number = MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM,
): ReviewDraftComment[][] {
  if (comments.length === 0)
    return []
  const sorted = comments.toSorted(compareReviewComments)

  let totalAttCount = 0
  let totalAttBytes = 0
  for (const comment of sorted) {
    totalAttCount += comment.attachments.length
    totalAttBytes += reviewCommentAttachmentBytes(comment)
  }
  if (
    totalAttCount <= maxAttachments
    && utf8ByteLength(reviewMessage(sorted)) + totalAttBytes <= maxBytes
  ) {
    return [sorted]
  }

  const chunks: ReviewDraftComment[][] = []
  let current: ReviewDraftComment[] = []
  let currentAttCount = 0
  let currentAttBytes = 0

  for (const comment of sorted) {
    const cAttCount = comment.attachments.length
    const cAttBytes = reviewCommentAttachmentBytes(comment)
    if (current.length === 0) {
      current = [comment]
      currentAttCount = cAttCount
      currentAttBytes = cAttBytes
      continue
    }
    const candidate = [...current, comment]
    const candAttCount = currentAttCount + cAttCount
    const candAttBytes = currentAttBytes + cAttBytes
    if (
      candAttCount <= maxAttachments
      && utf8ByteLength(reviewMessage(candidate, WORST_CASE_REVIEW_PART)) + candAttBytes <= maxBytes
    ) {
      current = candidate
      currentAttCount = candAttCount
      currentAttBytes = candAttBytes
      continue
    }
    chunks.push(current)
    current = [comment]
    currentAttCount = cAttCount
    currentAttBytes = cAttBytes
  }
  if (current.length > 0)
    chunks.push(current)
  return chunks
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
