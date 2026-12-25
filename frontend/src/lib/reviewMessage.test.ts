import type { MessageInitShape } from '@bufbuild/protobuf'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { compareReviewComments, quotedLines, reviewCommentLines, reviewMessage } from './reviewMessage'

interface MessageCase {
  name: string
  branch: string
  comments: {
    id: string
    file_path: string
    start_line: number
    end_line: number
    side: 'REVIEW_COMMENT_SIDE_NEW' | 'REVIEW_COMMENT_SIDE_OLD'
    quoted_hunk: string
    body: string
    created_at_ms: number
  }[]
  message: string
}

const { cases } = JSON.parse(readFileSync(
  resolve(import.meta.dirname, '../../../testdata/review_message_conformance.json'),
  'utf8',
)) as { cases: MessageCase[] }

function comment(init: MessageInitShape<typeof ReviewDraftCommentSchema>) {
  return create(ReviewDraftCommentSchema, { side: ReviewCommentSide.NEW, startLine: 1, endLine: 1, ...init })
}

describe('reviewMessage', () => {
  it.each(cases)('$name', ({ branch, comments, message }) => {
    const drafts = comments.map(draft => comment({
      id: draft.id,
      filePath: draft.file_path,
      startLine: draft.start_line,
      endLine: draft.end_line,
      side: draft.side === 'REVIEW_COMMENT_SIDE_OLD'
        ? ReviewCommentSide.OLD
        : ReviewCommentSide.NEW,
      quotedHunk: draft.quoted_hunk,
      body: draft.body,
      createdAtMs: BigInt(draft.created_at_ms),
    }))
    const given = [...drafts]
    expect(reviewMessage(branch, drafts)).toBe(message)
    // The store holds this array, so the message must not reorder it.
    expect(drafts).toEqual(given)
  })
})

describe('compareReviewComments', () => {
  // UTF-16 puts U+FF5E after U+1F600, and the bytes that Go compares put it before.
  it('orders paths by code point, and a prefix before the longer path', () => {
    const paths = ['a/😀.ts', 'a/～.ts', 'a/b', 'a']
    const sorted = paths.map(filePath => comment({ filePath })).toSorted(compareReviewComments)
    expect(sorted.map(({ filePath }) => filePath)).toEqual(['a', 'a/b', 'a/～.ts', 'a/😀.ts'])
  })
})

describe('reviewCommentLines', () => {
  it('says which lines, and marks the old version', () => {
    expect(reviewCommentLines(comment({}))).toBe('line 1')
    expect(reviewCommentLines(comment({ startLine: 3, endLine: 4, side: ReviewCommentSide.OLD }))).toBe('lines 3-4 (old version)')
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
