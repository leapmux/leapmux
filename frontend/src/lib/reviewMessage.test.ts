import type { JsonValue, MessageInitShape } from '@bufbuild/protobuf'
import type { ReviewDraftAttachmentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { create, fromJson } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  ReviewCommentSide,
  ReviewDraftCommentSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import {
  compareReviewComments,
  deriveReviewMessageInputIds,
  partitionReviewCommentChunks,
  quotedLines,
  reviewCommentLines,
  reviewMessage,
} from './reviewMessage'

interface MessageCase {
  name: string
  part_index?: number
  part_count?: number
  comments: JsonValue[]
  message: string
  input_ids_agent_id?: string
  input_ids?: string[]
}

const { cases } = JSON.parse(readFileSync(
  resolve(import.meta.dirname, '../../../testdata/review_message_conformance.json'),
  'utf8',
)) as { cases: MessageCase[] }

function fileDiffComment(
  filePath: string,
  opts: {
    id?: string
    repoRoot?: string
    branchName?: string
    side?: ReviewCommentSide
    oldStartLine?: number
    oldEndLine?: number
    newStartLine?: number
    newEndLine?: number
    body?: string
    attachments?: MessageInitShape<typeof ReviewDraftAttachmentSchema>[]
  } = {},
) {
  const side = opts.side ?? ReviewCommentSide.NEW
  return create(ReviewDraftCommentSchema, {
    id: opts.id ?? 'c1',
    repoRoot: opts.repoRoot ?? '/repo',
    branchName: opts.branchName ?? 'feat',
    anchor: {
      target: {
        case: 'fileDiff',
        value: {
          filePath,
          side,
          oldStartLine: side === ReviewCommentSide.NEW ? 0 : (opts.oldStartLine ?? 1),
          oldEndLine: side === ReviewCommentSide.NEW ? 0 : (opts.oldEndLine ?? 1),
          newStartLine: side === ReviewCommentSide.OLD ? 0 : (opts.newStartLine ?? 1),
          newEndLine: side === ReviewCommentSide.OLD ? 0 : (opts.newEndLine ?? 1),
        },
      },
    },
    body: opts.body ?? 'note',
    attachments: opts.attachments ?? [],
    createdAtMs: 1n,
  })
}

describe('reviewMessage', () => {
  it.each(cases)('$name', ({ part_index, part_count, comments, message, input_ids_agent_id, input_ids }) => {
    const drafts = comments.map(raw => fromJson(ReviewDraftCommentSchema, raw))
    const given = [...drafts]
    const part = part_index && part_count ? { index: part_index, count: part_count } : undefined
    expect(reviewMessage(drafts, part)).toBe(message)
    if (input_ids_agent_id) {
      expect(deriveReviewMessageInputIds(input_ids_agent_id, drafts, part)).toEqual(input_ids)
    }
    // The store holds this array, so the message must not reorder it.
    expect(drafts).toEqual(given)
  })
})

describe('compareReviewComments', () => {
  // UTF-16 puts U+FF5E after U+1F600, and the bytes that Go compares put it before.
  it('orders paths by code point, and a prefix before the longer path', () => {
    const paths = ['a/😀.ts', 'a/～.ts', 'a/b', 'a']
    const sorted = paths.map(filePath => fileDiffComment(filePath)).toSorted(compareReviewComments)
    expect(sorted.map(c => c.anchor?.target.case === 'fileDiff' ? c.anchor.target.value.filePath : '')).toEqual([
      'a',
      'a/b',
      'a/～.ts',
      'a/😀.ts',
    ])
  })
})

describe('reviewCommentLines', () => {
  it('formats old, new, and mixed diff line ranges', () => {
    expect(reviewCommentLines(fileDiffComment('a.ts'))).toBe('line 1')
    expect(reviewCommentLines(fileDiffComment('a.ts', {
      side: ReviewCommentSide.OLD,
      oldStartLine: 3,
      oldEndLine: 4,
    }))).toBe('lines 3-4 (old version)')
    expect(reviewCommentLines(fileDiffComment('a.ts', {
      side: ReviewCommentSide.BOTH,
      oldStartLine: 10,
      oldEndLine: 12,
      newStartLine: 10,
      newEndLine: 14,
    }))).toBe('diff (old 10-12, new 10-14)')
  })
})

describe('partitionReviewCommentChunks', () => {
  it('returns empty array for no comments', () => {
    expect(partitionReviewCommentChunks([])).toEqual([])
  })

  it('keeps comments in one chunk when within limits', () => {
    const c1 = fileDiffComment('a.go', { id: 'c1', body: 'first' })
    const c2 = fileDiffComment('b.go', { id: 'c2', body: 'second' })
    const chunks = partitionReviewCommentChunks([c2, c1], 4096, 10)
    expect(chunks).toHaveLength(1)
    expect(chunks[0]!.map(c => c.id)).toEqual(['c1', 'c2'])
  })

  it('splits on byte budget and attachment count consistently with Go', () => {
    const c1 = fileDiffComment('a.go', {
      id: 'c1',
      attachments: [{ id: 'a1', filename: 'f1.bin', mimeType: 'application/octet-stream', sizeBytes: 600n }],
    })
    const c2 = fileDiffComment('b.go', {
      id: 'c2',
      attachments: [{ id: 'a2', filename: 'f2.bin', mimeType: 'application/octet-stream', sizeBytes: 600n }],
    })
    const byteChunks = partitionReviewCommentChunks([c2, c1], 1000, 10)
    expect(byteChunks.map(ch => ch.map(c => c.id))).toEqual([['c1'], ['c2']])

    const att = (id: string) => ({ id, filename: `${id}.txt`, mimeType: 'text/plain', sizeBytes: 4n })
    const m1 = fileDiffComment('a.go', { id: 'm1', attachments: [att('1'), att('2')] })
    const m2 = fileDiffComment('b.go', { id: 'm2', attachments: [att('3'), att('4')] })
    const countChunks = partitionReviewCommentChunks([m1, m2], 100000, 3)
    expect(countChunks.map(ch => ch.map(c => c.id))).toEqual([['m1'], ['m2']])
  })
})

describe('quotedLines', () => {
  const file = (text: string) => new TextEncoder().encode(text)

  it('gives the lines without their line ends', () => {
    expect(quotedLines(file('a\n  b\r\nc\n'), 1, 1)).toBe('a')
    expect(quotedLines(file('a\n  b\r\nc\n'), 2, 3)).toBe('  b\nc')
    expect(quotedLines(file('a\n\nc'), 1, 3)).toBe('a\n\nc')
  })

  it('answers nothing for lines that the file does not have', () => {
    expect(quotedLines(file('a\nb\n'), 2, 3)).toBeUndefined()
    expect(quotedLines(file(''), 1, 1)).toBeUndefined()
    expect(quotedLines(file('a'), 0, 1)).toBeUndefined()
    expect(quotedLines(file('a\nb'), 2, 1)).toBeUndefined()
  })
})
