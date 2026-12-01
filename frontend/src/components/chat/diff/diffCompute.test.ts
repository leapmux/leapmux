import type { StructuredPatchHunk } from './diffTypes'
import { describe, expect, it } from 'vitest'
import { DIFF_DRAWN_LINE_LIMIT } from './diffBuilder'
import {
  computedPatchDiff,
  diffWithoutSearch,
  drawnLineLimitOf,
  fallbackDiff,
  LINE_DIFF_MAX_EDITS,
  maxLineEditsOf,
  replacedWholeHunks,
} from './diffCompute'
import { computeDiff } from './diffSearch'

describe('drawnLineLimitOf', () => {
  it('answers DIFF_DRAWN_LINE_LIMIT for an input that states no limit', () => {
    expect(drawnLineLimitOf({ kind: 'texts', oldText: 'a', newText: 'b' })).toBe(DIFF_DRAWN_LINE_LIMIT)
    expect(drawnLineLimitOf({ kind: 'hunks', hunks: [] })).toBe(DIFF_DRAWN_LINE_LIMIT)
  })

  it('answers the limit that the input states, zero and infinity included', () => {
    expect(drawnLineLimitOf({
      kind: 'texts',
      oldText: 'a',
      newText: 'b',
      drawnLineLimit: 10,
    })).toBe(10)
    expect(drawnLineLimitOf({ kind: 'hunks', hunks: [], drawnLineLimit: 0 })).toBe(0)
    expect(drawnLineLimitOf({
      kind: 'texts',
      oldText: 'a',
      newText: 'b',
      drawnLineLimit: Number.POSITIVE_INFINITY,
    })).toBe(Number.POSITIVE_INFINITY)
  })
})

describe('maxLineEditsOf', () => {
  it('answers LINE_DIFF_MAX_EDITS for an input that states no limit', () => {
    expect(maxLineEditsOf({ kind: 'texts', oldText: 'a', newText: 'b' })).toBe(LINE_DIFF_MAX_EDITS)
  })

  it('answers the limit that the input states, zero included', () => {
    expect(maxLineEditsOf({
      kind: 'texts',
      oldText: 'a',
      newText: 'b',
      maxLineEdits: 5000,
    })).toBe(5000)
    expect(maxLineEditsOf({
      kind: 'texts',
      oldText: 'a',
      newText: 'b',
      maxLineEdits: 0,
    })).toBe(0)
  })
})

describe('replacedWholeHunks', () => {
  it('removes every old line and adds every new line in one hunk', () => {
    expect(replacedWholeHunks('a\nb\n', 'c\n')).toEqual([
      {
        oldStart: 1,
        oldLines: 2,
        newStart: 1,
        newLines: 1,
        lines: ['-a', '-b', '+c'],
      },
    ])
  })

  it('answers no hunk for equal texts', () => {
    expect(replacedWholeHunks('same\n', 'same\n')).toEqual([])
    expect(replacedWholeHunks('', '')).toEqual([])
  })

  it('counts no line on an empty side', () => {
    expect(replacedWholeHunks('', 'x')).toEqual([
      {
        oldStart: 1,
        oldLines: 0,
        newStart: 1,
        newLines: 1,
        lines: ['+x'],
      },
    ])
    expect(replacedWholeHunks('x\n', '')).toEqual([
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 0,
        lines: ['-x'],
      },
    ])
  })

  it('keeps an empty line in the middle of a text', () => {
    expect(replacedWholeHunks('a\n\nb', 'c')[0]?.lines).toEqual(['-a', '-', '-b', '+c'])
  })
})

describe('diffWithoutSearch', () => {
  it('answers synchronously for a pre-parsed patch without hitting the diff worker', () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 0,
        newStart: 1,
        newLines: 1,
        lines: ['+a'],
      },
    ]
    const diff = diffWithoutSearch({ kind: 'hunks', hunks, drawnLineLimit: 12 })
    expect(diff).toEqual({
      hunks,
      wholeReplacement: null,
      drawnLineLimit: 12,
    })
    expect(diff?.hunks).toBe(hunks)
  })

  it('answers undefined for two different texts that both hold lines', () => {
    expect(diffWithoutSearch({ kind: 'texts', oldText: 'a\n', newText: 'b\n' })).toBeUndefined()
  })

  it.each([
    ['a created file', '', 'a\nb\n'],
    ['a deleted file', 'a\nb\n', ''],
    ['equal texts', 'same\n', 'same\n'],
    ['two empty texts', '', ''],
  ] as const)('answers the diff that computeDiff answers for %s', (_label, oldText, newText) => {
    const input = { kind: 'texts', oldText, newText } as const

    expect(diffWithoutSearch(input)).toEqual(computeDiff(input))
  })
})

describe('computedPatchDiff', () => {
  const hunks: StructuredPatchHunk[] = [
    {
      oldStart: 1,
      oldLines: 1,
      newStart: 1,
      newLines: 1,
      lines: ['-let a', '+let b'],
    },
  ]

  it('keeps the hunks of the patch uncut with the line limit of the input', () => {
    const diff = computedPatchDiff({ kind: 'hunks', hunks, drawnLineLimit: 3 })

    expect(diff.hunks).toBe(hunks)
    expect(diff.wholeReplacement).toBeNull()
    expect(diff.drawnLineLimit).toBe(3)
  })

  it('matches computeDiff for a patch input', () => {
    const input = { kind: 'hunks', hunks } as const

    expect(computedPatchDiff(input)).toEqual(computeDiff(input))
  })
})

describe('fallbackDiff', () => {
  it('replaces the whole old text with the new one', () => {
    expect(fallbackDiff({ kind: 'texts', oldText: 'a\n', newText: 'b\n' })).toEqual({
      hunks: replacedWholeHunks('a\n', 'b\n'),
      wholeReplacement: 'not-computed',
      drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
    })
  })

  it('states no replacement when one side is empty, because the whole replacement is then the minimal diff', () => {
    expect(fallbackDiff({ kind: 'texts', oldText: '', newText: 'b\n' })).toEqual({
      hunks: replacedWholeHunks('', 'b\n'),
      wholeReplacement: null,
      drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
    })
    expect(fallbackDiff({ kind: 'texts', oldText: 'a\n', newText: '' }).wholeReplacement).toBeNull()
  })

  it('states no replacement for equal texts', () => {
    expect(fallbackDiff({ kind: 'texts', oldText: 'a\n', newText: 'a\n' })).toEqual({
      hunks: [],
      wholeReplacement: null,
      drawnLineLimit: DIFF_DRAWN_LINE_LIMIT,
    })
  })

  it('carries the line limit of the input', () => {
    expect(fallbackDiff({
      kind: 'texts',
      oldText: 'a\n',
      newText: 'b\n',
      drawnLineLimit: Number.POSITIVE_INFINITY,
    }).drawnLineLimit).toBe(Number.POSITIVE_INFINITY)
    expect(fallbackDiff({ kind: 'hunks', hunks: [], drawnLineLimit: 0 }).drawnLineLimit).toBe(0)
  })

  it('keeps the hunks of a patch', () => {
    const hunks: StructuredPatchHunk[] = [
      {
        oldStart: 1,
        oldLines: 1,
        newStart: 1,
        newLines: 1,
        lines: ['-a', '+b'],
      },
    ]

    const diff = fallbackDiff({ kind: 'hunks', hunks })

    expect(diff.hunks).toBe(hunks)
    expect(diff.wholeReplacement).toBeNull()
  })
})
