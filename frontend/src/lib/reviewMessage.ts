import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { sha256 } from '@noble/hashes/sha2.js'
import { bytesToHex } from '@noble/hashes/utils.js'
import {
  MAX_AGENT_INPUT_ATTACHMENTS_PER_ITEM,
  MAX_AGENT_INPUT_ITEM_BYTES,
} from '~/generated/contracts/agent-input'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatChatQuote, formatFileMention } from './quoteUtils'
import { utf8ByteLength } from './validate'

const REVIEW_INPUT_ID_LENGTH = 48
const REVIEW_INPUT_ID_DOMAIN = 'leapmux review message'
const utf8Encoder = new TextEncoder()

export const REVIEW_INPUT_ID_COUNT = 3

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

function formatLineRange(start: number, end: number): string {
  return start === end ? `${start}` : `${start}-${end}`
}

function formatLineSpec(start: number, end: number): string {
  return start === end ? `line ${start}` : `lines ${start}-${end}`
}

function formatLineCount(count: number): string {
  return count === 1 ? '1 line' : `${count} lines`
}

function fileLinesVersionSuffix(diffBase: string): string {
  switch (diffBase) {
    case '':
    case 'working':
      return ''
    case 'merge-base':
    case 'base':
      return '(base version)'
    case 'head':
      return '(HEAD version)'
    case 'staged':
      return '(staged version)'
    default:
      return `(${diffBase} version)`
  }
}

/**
 * Human-readable line or target specifier for one draft comment:
 * - `line 218` / `lines 3-4 (old version)` / `diff (old 10-12, new 10-14)`
 * - `v2, Section 3` for artifacts
 * - `message #12` for chat messages
 * - `1 line` / `3 lines` for terminal selections
 */
export function reviewCommentLines(comment: Pick<ReviewDraftComment, 'anchor'>): string {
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
    case 'fileLines': {
      const spec = formatLineSpec(target.value.startLine, target.value.endLine)
      const suffix = fileLinesVersionSuffix(target.value.diffBase)
      return suffix ? `${spec} ${suffix}` : spec
    }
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
    case 'terminal':
      return formatLineCount(target.value.lineCount)
    default:
      return ''
  }
}

/** Full location header line for one comment inside a compiled review message. */
function reviewCommentLocation(comment: ReviewDraftComment): string {
  const target = comment.anchor?.target
  switch (target?.case) {
    case 'fileDiff':
    case 'fileLines':
      return `${formatFileMention(target.value.filePath)}, ${reviewCommentLines(comment)}`
    case 'fileQuote': {
      const base = formatFileMention(target.value.filePath)
      const lines = reviewCommentLines(comment)
      return lines ? `${base}, ${lines}` : base
    }
    case 'artifact': {
      const a = target.value
      const base = `At ${a.artifactTitle} v${a.artifactOrdinal}`
      return a.elementLabel ? `${base}, ${a.elementLabel}` : base
    }
    case 'chatMessage':
      return `From ${target.value.agentTitle} (message #${target.value.messageSeq})`
    case 'terminal':
      return `From terminal ${target.value.terminalTitle} (${formatLineCount(target.value.lineCount)})`
    default:
      return ''
  }
}

/** By Unicode code point, as Go compares two strings with `strings.Compare`. */
function compareText(a: string, b: string): number {
  if (a === b)
    return 0
  let i = 0
  let j = 0
  while (i < a.length && j < b.length) {
    const ca = a.codePointAt(i)!
    const cb = b.codePointAt(j)!
    if (ca !== cb)
      return ca - cb
    i += ca > 0xFFFF ? 2 : 1
    j += cb > 0xFFFF ? 2 : 1
  }
  return i < a.length ? 1 : -1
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
    case 'terminal':
      return 3
    default:
      return 4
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
    case 3: {
      const terminalA = a.anchor?.target.case === 'terminal' ? a.anchor.target.value : undefined
      const terminalB = b.anchor?.target.case === 'terminal' ? b.anchor.target.value : undefined
      return compareText(terminalA?.terminalTitle ?? '', terminalB?.terminalTitle ?? '')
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

function formatCommentBlock(comment: ReviewDraftComment): string {
  const sections: string[] = []
  const loc = reviewCommentLocation(comment)
  if (loc)
    sections.push(loc)
  const quote = formatQuoteBlock(comment)
  if (quote)
    sections.push(quote)
  sections.push(comment.body)
  if (comment.attachments.length > 0) {
    sections.push(`Attachments: ${comment.attachments.map(att => att.filename).join(', ')}`)
  }
  return sections.join('\n\n')
}

function messageHeader(branch: string | undefined, part?: ReviewMessagePart): string {
  const baseHeader = branch
    ? `Review comments on the branch ${branch}`
    : 'Review comments'
  return part && part.count > 1 && part.index >= 1
    ? `${baseHeader} (part ${part.index}/${part.count}):`
    : `${baseHeader}:`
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
  const header = messageHeader(sharedBranchName(sorted), part)
  const parts = [header, ...sorted.map(formatCommentBlock)]
  return parts.join('\n\n')
}

function deriveReviewId(parts: readonly string[]): string {
  let payload = REVIEW_INPUT_ID_DOMAIN
  for (const part of parts) {
    payload += `:${utf8ByteLength(part)}:${part}`
  }
  return bytesToHex(sha256(utf8Encoder.encode(payload))).slice(0, REVIEW_INPUT_ID_LENGTH)
}

/**
 * Derives `REVIEW_INPUT_ID_COUNT` deterministic 48-char idempotency input IDs
 * matching Go's `reviewmessage.DeriveInputIDs` byte-for-byte.
 */
export function deriveReviewMessageInputIds(
  agentId: string,
  comments: readonly ReviewDraftComment[],
  part?: ReviewMessagePart,
): string[] {
  const sorted = comments.toSorted(compareReviewComments)
  const message = reviewMessage(sorted, part)
  const sortedIds = sorted.map(c => c.id).toSorted(compareText)
  const attachmentParts: string[] = []
  let attachmentCount = 0
  for (const comment of sorted) {
    for (const att of comment.attachments) {
      attachmentCount++
      attachmentParts.push(
        att.filename,
        att.mimeType,
        bytesToHex(sha256(att.data ?? new Uint8Array())),
      )
    }
  }
  const baseParts: string[] = [
    agentId,
    String(sortedIds.length),
    ...sortedIds,
    message,
    String(attachmentCount),
    ...attachmentParts,
  ]
  const out: string[] = []
  for (let i = 1; i <= REVIEW_INPUT_ID_COUNT; i++) {
    out.push(deriveReviewId([...baseParts, String(i)]))
  }
  return out
}

function reviewCommentAttachmentBytes(comment: ReviewDraftComment): number {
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

  const blockBytes: number[] = []
  const attCounts: number[] = []
  const attBytes: number[] = []
  let totalAttCount = 0
  let totalAttBytes = 0
  let totalBodyBytes = 0
  for (let i = 0; i < sorted.length; i++) {
    const comment = sorted[i]!
    const bytes = utf8ByteLength(formatCommentBlock(comment))
    const count = comment.attachments.length
    const aBytes = reviewCommentAttachmentBytes(comment)
    blockBytes.push(bytes)
    attCounts.push(count)
    attBytes.push(aBytes)
    totalAttCount += count
    totalAttBytes += aBytes
    totalBodyBytes += 2 + bytes
  }
  const singleHeaderBytes = utf8ByteLength(messageHeader(sharedBranchName(sorted)))
  if (
    totalAttCount <= maxAttachments
    && singleHeaderBytes + totalBodyBytes + totalAttBytes <= maxBytes
  ) {
    return [sorted]
  }

  const chunks: ReviewDraftComment[][] = []
  let current: ReviewDraftComment[] = []
  let currentAttCount = 0
  let currentAttBytes = 0
  let currentBodyBytes = 0
  let chunkRepoRoot = ''
  let chunkBranch = ''
  let chunkSameBranch = false

  const startChunk = (i: number, comment: ReviewDraftComment) => {
    current = [comment]
    currentAttCount = attCounts[i]!
    currentAttBytes = attBytes[i]!
    currentBodyBytes = 2 + blockBytes[i]!
    chunkRepoRoot = comment.repoRoot
    chunkBranch = comment.branchName
    chunkSameBranch = Boolean(chunkRepoRoot && chunkBranch)
  }

  for (let i = 0; i < sorted.length; i++) {
    const comment = sorted[i]!
    if (current.length === 0) {
      startChunk(i, comment)
      continue
    }
    const candAttCount = currentAttCount + attCounts[i]!
    const candAttBytes = currentAttBytes + attBytes[i]!
    const candBodyBytes = currentBodyBytes + 2 + blockBytes[i]!
    const candSameBranch: boolean = chunkSameBranch
      && comment.repoRoot === chunkRepoRoot
      && comment.branchName === chunkBranch
    const headerBytes = utf8ByteLength(messageHeader(candSameBranch ? chunkBranch : undefined, WORST_CASE_REVIEW_PART))
    if (
      candAttCount <= maxAttachments
      && headerBytes + candBodyBytes + candAttBytes <= maxBytes
    ) {
      current.push(comment)
      currentAttCount = candAttCount
      currentAttBytes = candAttBytes
      currentBodyBytes = candBodyBytes
      chunkSameBranch = candSameBranch
      continue
    }
    chunks.push(current)
    startChunk(i, comment)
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
