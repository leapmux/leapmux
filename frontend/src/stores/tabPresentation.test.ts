import { describe, expect, it } from 'vitest'
import { TabDisplayMode, TabFileDiffBase, TabFileViewMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { toFileOpenSource } from './repoGit'
import { decodeDisplayMode, decodeFileDiffBase, decodeFileViewMode, encodeDisplayMode, encodeFileDiffBase, encodeFileViewMode, initialFileModes, showsSameFileContent } from './tabPresentation'

describe('tab presentation', () => {
  it.each([
    ['render', 1],
    ['source', 2],
    ['split', 3],
  ] as const)('round-trips display mode %s as %i', (mode, value) => {
    expect(encodeDisplayMode(mode)).toBe(value)
    expect(decodeDisplayMode(value)).toBe(mode)
  })

  it.each([
    ['working', 1],
    ['head', 2],
    ['staged', 3],
    ['unified-diff', 4],
    ['split-diff', 5],
    ['merge-base', 6],
  ] as const)('round-trips file view mode %s as %i', (mode, value) => {
    expect(encodeFileViewMode(mode)).toBe(value)
    expect(decodeFileViewMode(value)).toBe(mode)
  })

  it.each([
    undefined,
    0,
    -1,
    4,
    5,
    Number.MAX_SAFE_INTEGER,
    1.5,
    Number.NaN,
    Number.POSITIVE_INFINITY,
  ])('ignores an unknown display preference %s', (value) => {
    expect(decodeDisplayMode(value)).toBeUndefined()
  })

  it.each([
    undefined,
    0,
    -1,
    7,
    Number.MAX_SAFE_INTEGER,
    1.5,
    Number.NaN,
    Number.POSITIVE_INFINITY,
  ])('ignores an unknown file view preference %s', (value) => {
    expect(decodeFileViewMode(value)).toBeUndefined()
  })

  it.each([
    ['head-vs-working', 1],
    ['head-vs-staged', 2],
    ['merge-base-vs-working', 3],
    ['merge-base-vs-head', 4],
  ] as const)('round-trips diff base %s as %i', (base, value) => {
    expect(encodeFileDiffBase(base)).toBe(value)
    expect(decodeFileDiffBase(value)).toBe(base)
  })

  it.each([
    undefined,
    0,
    -1,
    5,
    Number.MAX_SAFE_INTEGER,
    1.5,
    Number.NaN,
    Number.POSITIVE_INFINITY,
  ])('ignores an unknown diff base %s', (value) => {
    expect(decodeFileDiffBase(value)).toBeUndefined()
  })
})

describe('presentation enum coverage', () => {
  it('maps every nonzero display enum exactly once', () => {
    const mapped = (['render', 'source', 'split'] as const).map(encodeDisplayMode)
    const declared = Object.values(TabDisplayMode).filter(value => typeof value === 'number' && value !== 0)
    expect(new Set(mapped).size).toBe(mapped.length)
    expect(mapped.toSorted()).toEqual(declared.toSorted())
  })

  it('maps every nonzero file view enum exactly once', () => {
    const mapped = ([
      'working',
      'head',
      'staged',
      'unified-diff',
      'split-diff',
      'merge-base',
    ] as const).map(encodeFileViewMode)
    const declared = Object.values(TabFileViewMode).filter(value => typeof value === 'number' && value !== 0)
    expect(new Set(mapped).size).toBe(mapped.length)
    expect(mapped.toSorted()).toEqual(declared.toSorted())
  })

  it('maps every nonzero diff base enum exactly once', () => {
    const mapped = (['head-vs-working', 'head-vs-staged', 'merge-base-vs-working', 'merge-base-vs-head'] as const).map(encodeFileDiffBase)
    const declared = Object.values(TabFileDiffBase).filter(value => typeof value === 'number' && value !== 0)
    expect(new Set(mapped).size).toBe(mapped.length)
    expect(mapped.toSorted()).toEqual(declared.toSorted())
  })
})

describe('initialFileModes', () => {
  it.each([
    [
      'changed',
      'unified',
      'unified-diff',
      'head-vs-working',
    ],
    [
      'changed',
      'split',
      'split-diff',
      'head-vs-working',
    ],
    [
      'unstaged',
      'split',
      'split-diff',
      'head-vs-working',
    ],
    [
      'staged',
      'unified',
      'unified-diff',
      'head-vs-staged',
    ],
    [
      'staged',
      'split',
      'split-diff',
      'head-vs-staged',
    ],
  ] as const)('opens a %s file in the %s layout as %s', (openSource, diffView, fileViewMode, fileDiffBase) => {
    expect(initialFileModes(openSource, diffView)).toEqual({ fileViewMode, fileDiffBase })
  })

  it.each([undefined, 'all'] as const)('opens a file from the source %s without a diff in each layout', (openSource) => {
    expect(initialFileModes(openSource, 'unified')).toEqual({ fileViewMode: 'working' })
    expect(initialFileModes(openSource, 'split')).toEqual({ fileViewMode: 'working' })
  })

  it('maps PrimaryFilesTab and UncommittedSubFilter consistently with initialFileModes', () => {
    expect(initialFileModes(toFileOpenSource('all'), 'unified')).toEqual({ fileViewMode: 'working' })
    expect(initialFileModes(toFileOpenSource('branch'), 'unified')).toEqual({
      fileViewMode: 'unified-diff',
      fileDiffBase: 'merge-base-vs-working',
    })
    expect(initialFileModes(toFileOpenSource('changes', 'staged'), 'unified')).toEqual({
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-staged',
    })
    expect(initialFileModes(toFileOpenSource('changes', 'all'), 'unified')).toEqual({
      fileViewMode: 'unified-diff',
      fileDiffBase: 'head-vs-working',
    })
    expect(initialFileModes(toFileOpenSource('changes', 'unstaged'), 'split')).toEqual({
      fileViewMode: 'split-diff',
      fileDiffBase: 'head-vs-working',
    })
  })
})

describe('showsSameFileContent', () => {
  it('treats the two layouts of a diff as one content', () => {
    expect(showsSameFileContent('unified-diff', 'split-diff')).toBe(true)
    expect(showsSameFileContent('split-diff', 'split-diff')).toBe(true)
    expect(showsSameFileContent('working', 'working')).toBe(true)
  })

  it.each([
    ['working', 'unified-diff'],
    ['split-diff', 'working'],
    ['head', 'staged'],
  ] as const)('keeps %s and %s apart', (left, right) => {
    expect(showsSameFileContent(left, right)).toBe(false)
  })
})
