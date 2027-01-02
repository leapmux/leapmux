import type { AnchorPlacement, FileView, ShownFileView } from './anchorPlacement'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { anchorPlacement, fileModesOf, holdsQuote, needsMergeBase, plainViewOf, writtenView } from './anchorPlacement'
import { cutToUtf8Bytes } from './quoteUtils'

const VIEWS = [
  'working',
  'head',
  'staged',
  'merge-base',
  'head-vs-working',
  'head-vs-staged',
  'merge-base-vs-working',
  'merge-base-vs-head',
  'reviewed-vs-working',
] as const satisfies FileView[]

const lines = (diffBase: string) => create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: { diffBase, startLine: 3, endLine: 5 } } })
function diff(diffBase: string, side: ReviewCommentSide) {
  return create(ReviewCommentAnchorSchema, { target: { case: 'fileDiff', value: {
    diffBase,
    side,
    ...(side === ReviewCommentSide.NEW ? {} : { oldStartLine: 10, oldEndLine: 11 }),
    ...(side === ReviewCommentSide.OLD ? {} : { newStartLine: 20, newEndLine: 21 }),
  } } })
}
const quote = create(ReviewCommentAnchorSchema, { target: { case: 'fileQuote', value: { quoteExact: 'text' } } })
const { OLD, NEW, BOTH } = ReviewCommentSide

const shown = (view: FileView, over: Partial<ShownFileView> = {}): ShownFileView => ({ view, baseRef: '', isReviewGone: false, ...over })
/** Where the card of an anchor stands in each view, such as `+20` on the right and `-10` on the left. */
function everywhere(anchor: Parameters<typeof anchorPlacement>[0], over: Partial<ShownFileView> = {}, baseRef?: string) {
  return Object.fromEntries(VIEWS.flatMap((view) => {
    const placement = anchorPlacement(anchor, baseRef, shown(view, over))
    return placement ? [[view, `${placement.side === 'additions' ? '+' : '-'}${placement.lineNumber}`]] : []
  }))
}

describe('anchorPlacement', () => {
  it.each([
    ['lines of the working file', lines('working'), { 'working': '+5', 'head-vs-working': '+5', 'merge-base-vs-working': '+5', 'reviewed-vs-working': '+5' }],
    ['lines without a version', lines(''), { 'working': '+5', 'head-vs-working': '+5', 'merge-base-vs-working': '+5', 'reviewed-vs-working': '+5' }],
    // HEAD is on the left of the diff with the working file, and the card goes with its version.
    ['lines of HEAD', lines('head'), { 'head': '+5', 'head-vs-working': '-5', 'head-vs-staged': '-5', 'merge-base-vs-head': '+5' }],
    ['lines of the index', lines('staged'), { 'staged': '+5', 'head-vs-staged': '+5' }],
    ['lines of the merge base', lines('merge-base'), { 'merge-base': '+5', 'merge-base-vs-working': '-5', 'merge-base-vs-head': '-5' }],
    ['lines of the older name of the merge base', lines('base'), { 'merge-base': '+5', 'merge-base-vs-working': '-5', 'merge-base-vs-head': '-5' }],
    ['new lines of head-vs-working', diff('head-vs-working', NEW), { 'working': '+21', 'head-vs-working': '+21', 'merge-base-vs-working': '+21', 'reviewed-vs-working': '+21' }],
    ['old lines of head-vs-working', diff('head-vs-working', OLD), { 'head': '+11', 'head-vs-working': '-11', 'head-vs-staged': '-11', 'merge-base-vs-head': '+11' }],
    ['both sides of head-vs-working', diff('head-vs-working', BOTH), { 'head-vs-working': '+21' }],
    ['new lines of head-vs-staged', diff('head-vs-staged', NEW), { 'staged': '+21', 'head-vs-staged': '+21' }],
    ['old lines of head-vs-staged', diff('head-vs-staged', OLD), { 'head': '+11', 'head-vs-working': '-11', 'head-vs-staged': '-11', 'merge-base-vs-head': '+11' }],
    ['both sides of head-vs-staged', diff('head-vs-staged', BOTH), { 'head-vs-staged': '+21' }],
    ['new lines of merge-base-vs-working', diff('merge-base-vs-working', NEW), { 'working': '+21', 'head-vs-working': '+21', 'merge-base-vs-working': '+21', 'reviewed-vs-working': '+21' }],
    ['old lines of merge-base-vs-working', diff('merge-base-vs-working', OLD), { 'merge-base': '+11', 'merge-base-vs-working': '-11', 'merge-base-vs-head': '-11' }],
    ['both sides of merge-base-vs-working', diff('merge-base-vs-working', BOTH), { 'merge-base-vs-working': '+21' }],
    ['new lines of merge-base-vs-head', diff('merge-base-vs-head', NEW), { 'head': '+21', 'head-vs-working': '-21', 'head-vs-staged': '-21', 'merge-base-vs-head': '+21' }],
    ['old lines of merge-base-vs-head', diff('merge-base-vs-head', OLD), { 'merge-base': '+11', 'merge-base-vs-working': '-11', 'merge-base-vs-head': '-11' }],
    ['both sides of merge-base-vs-head', diff('merge-base-vs-head', BOTH), { 'merge-base-vs-head': '+21' }],
    ['new lines since the last review', diff('reviewed-vs-working', NEW), { 'working': '+21', 'head-vs-working': '+21', 'merge-base-vs-working': '+21', 'reviewed-vs-working': '+21' }],
    ['old lines since the last review', diff('reviewed-vs-working', OLD), { 'reviewed-vs-working': '-11' }],
    ['both sides since the last review', diff('reviewed-vs-working', BOTH), { 'reviewed-vs-working': '+21' }],
    // The command line specifies no diff.
    ['old lines of the command line', diff('', OLD), { 'merge-base': '+11', 'merge-base-vs-working': '-11', 'merge-base-vs-head': '-11' }],
    ['a quote, which has no line', quote, {}],
    ['no anchor', undefined, {}],
  ])('shows %s in each view of its version', (_name, anchor, expected) => {
    expect(everywhere(anchor)).toEqual(expected)
  })

  it('marks the lines of each side', () => {
    expect(anchorPlacement(diff('head-vs-working', BOTH), undefined, shown('head-vs-working'))?.ranges).toEqual([
      { side: 'deletions', start: 10, end: 11 },
      { side: 'additions', start: 20, end: 21 },
    ])
    expect(anchorPlacement(diff('head-vs-working', OLD), undefined, shown('head'))?.ranges).toEqual([{ side: 'additions', start: 10, end: 11 }])
  })

  describe('with two base branches', () => {
    const release = { baseRef: 'refs/heads/release' }

    it('shows lines of a merge base only against their own base branch', () => {
      const old = diff('merge-base-vs-working', OLD)
      expect(everywhere(old, release, 'refs/heads/release')).toEqual(everywhere(old))
      expect(everywhere(old, release, '')).toEqual({})
      expect(everywhere(old, {}, 'refs/heads/release')).toEqual({})
      expect(everywhere(diff('merge-base-vs-working', BOTH), release, '')).toEqual({})
    })

    it('ignores the base branch for every other version', () => {
      const added = diff('merge-base-vs-working', NEW)
      expect(everywhere(added, release, '')).toEqual(everywhere(added))
    })

    it('matches each base branch for a draft comment, which records none', () => {
      const old = diff('merge-base-vs-working', OLD)
      expect(everywhere(old, release)).toEqual(everywhere(old))
    })
  })

  it('shows the lines of a review that is gone in the diff of the branch', () => {
    const gone = { isReviewGone: true }
    expect(everywhere(diff('reviewed-vs-working', OLD), gone)).toMatchObject({ 'merge-base-vs-working': '-11' })
    expect(everywhere(diff('reviewed-vs-working', BOTH), gone)).toMatchObject({ 'merge-base-vs-working': '+21' })
    expect(everywhere(diff('reviewed-vs-working', OLD), gone)).not.toHaveProperty('merge-base')
    // The new lines need no exception.
    expect(everywhere(diff('reviewed-vs-working', NEW), gone)).toEqual(everywhere(diff('reviewed-vs-working', NEW)))
  })

  it('gives the line 0 to a damaged anchor', () => {
    const damaged = create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: { diffBase: 'head' } } })
    expect(anchorPlacement(damaged, undefined, shown('head'))?.lineNumber).toBe(0)
  })
})

describe('holdsQuote', () => {
  /** A card on lines of the right side, from `start` on. */
  const onRight = (start: number, end: number): AnchorPlacement => ({ side: 'additions', lineNumber: end, ranges: [{ side: 'additions', start, end }] })
  /** A card on lines of both sides. */
  const onBoth = (old: [number, number], added: [number, number]): AnchorPlacement => ({
    side: 'additions',
    lineNumber: added[1],
    ranges: [{ side: 'deletions', start: old[0], end: old[1] }, { side: 'additions', start: added[0], end: added[1] }],
  })
  const textOf = (right: string, left = '', isCut = false) => {
    const lines = { additions: right.split('\n'), deletions: left.split('\n') }
    return { lineAt: (side: 'additions' | 'deletions', line: number) => lines[side][line - 1], isCut }
  }
  const FILE = 'package retry\n\nfunc delay() {\n\treturn base\n}'

  it.each([
    ['the whole line', 'func delay() {', onRight(3, 3)],
    ['a part of a line', 'delay()', onRight(3, 3)],
    ['parts of two lines', '() {\n\treturn', onRight(3, 4)],
    ['fewer lines than the range', '\treturn base', onRight(3, 5)],
    ['no text', '', onRight(3, 3)],
    ['only white space', ' \n\t', onRight(3, 3)],
    ['two parts of a line around a gap', 'func…() {', onRight(3, 3)],
    ['two parts of two lines around a gap', 'func…\n…base', onRight(3, 4)],
    ['a line end at the end', '\treturn base\n', onRight(4, 4)],
    ['other line ends', 'func delay() {\r\n\treturn base\r\n', onRight(3, 4)],
    ['trailing white space', 'func delay() {  \n\treturn base\t', onRight(3, 4)],
    // The app decodes the file without the mark, and the command line quotes it.
    ['a byte order mark', '\uFEFFpackage retry', onRight(1, 1)],
    ['the line 0 of a damaged anchor', 'package retry', onRight(0, 1)],
  ])('is true for %s', (_name, quote, placement) => {
    expect(holdsQuote(quote, placement, textOf(FILE))).toBe(true)
  })

  it.each([
    ['another line', 'func delay() {', onRight(4, 4)],
    ['a change inside the lines', 'func delay() {\n\treturn\n}', onRight(3, 5)],
    ['a line that came in between', 'func delay() {\n}', onRight(3, 5)],
    ['two parts in the other order', '() {…func', onRight(3, 3)],
    ['a part that the line has only once', '() {…() {', onRight(3, 3)],
    ['lines after the end of the file', '}\n}', onRight(5, 6)],
  ])('is false for %s', (_name, quote, placement) => {
    expect(holdsQuote(quote, placement, textOf(FILE))).toBe(false)
  })

  it('ignores trailing white space and line ends in the file also', () => {
    expect(holdsQuote('func delay() {\n\treturn base', onRight(1, 2), textOf('func delay() {\r\n\treturn base  \r'))).toBe(true)
  })

  it('accepts a gap that starts inside the trailing white space of a line', () => {
    expect(holdsQuote('old …\nnext', onRight(1, 2), textOf('old  \nnext'))).toBe(true)
  })

  it('accepts the other number of replacement characters that the command line writes', () => {
    expect(holdsQuote('caf\uFFFD!', onRight(1, 1), textOf('caf\uFFFD\uFFFD\uFFFD!'))).toBe(true)
  })

  it('cannot tell for a line that the view does not have, when the version can have it', () => {
    expect(holdsQuote('other', onRight(5, 6), textOf(FILE, '', true))).toBe(true)
    // Each line is there, so the view can tell.
    expect(holdsQuote('other', onRight(4, 5), textOf(FILE, '', true))).toBe(false)
  })

  describe('with a patch over both sides', () => {
    const LEFT = 'a\nold\n\nend'
    const RIGHT = 'a\nnew\n\nend'
    const PATCH = ' a\n-old\n+new\n \n end'
    const placement = onBoth([1, 4], [1, 4])

    it('compares each side with its own lines', () => {
      expect(holdsQuote(PATCH, placement, textOf(RIGHT, LEFT))).toBe(true)
      expect(holdsQuote(PATCH, placement, textOf(RIGHT, RIGHT))).toBe(false)
      expect(holdsQuote(PATCH, placement, textOf(LEFT, LEFT))).toBe(false)
      expect(holdsQuote(PATCH, placement, textOf(LEFT, RIGHT))).toBe(false)
    })

    it('accepts an empty line that lost the space before it, and other line ends', () => {
      const trimmed = PATCH.replace('\n \n', '\n\n')
      for (const patch of [trimmed, PATCH.replaceAll('\n', '\r\n'), trimmed.replaceAll('\n', '\r\n')])
        expect(holdsQuote(patch, placement, textOf(RIGHT, LEFT))).toBe(true)
    })

    it('ignores a side without text', () => {
      expect(holdsQuote('+new', onBoth([40, 40], [2, 2]), textOf(RIGHT, LEFT))).toBe(true)
      expect(holdsQuote('-old\n+new', onBoth([40, 40], [2, 2]), textOf(RIGHT, LEFT))).toBe(false)
    })

    it('needs only the stored part of a quote that the size limit cut, wherever the cut is', () => {
      for (const [quote, where, text] of [[PATCH, placement, textOf(RIGHT, LEFT)], [FILE, onRight(1, 5), textOf(FILE)]] as const) {
        for (let limit = 0; limit <= quote.length; limit++)
          expect(holdsQuote(cutToUtf8Bytes(quote, limit).text, where, text), `cut at ${limit}`).toBe(true)
      }
    })
  })
})

describe('the view of an anchor', () => {
  it('is the one where the user wrote it', () => {
    expect([lines('head'), lines('base'), lines(''), diff('head-vs-staged', NEW), diff('', NEW), diff('reviewed-vs-working', OLD), quote, undefined].map(writtenView))
      .toEqual(['head', 'merge-base', 'working', 'head-vs-staged', 'merge-base-vs-working', 'reviewed-vs-working', undefined, undefined])
  })

  it('has a plain form for one version that a viewer can show alone', () => {
    expect([diff('head-vs-working', OLD), diff('head-vs-staged', NEW), diff('head-vs-working', BOTH), diff('reviewed-vs-working', OLD), quote].map(plainViewOf))
      .toEqual(['head', 'staged', undefined, undefined, undefined])
  })

  it('needs a merge base only for its lines', () => {
    expect([diff('merge-base-vs-working', OLD), diff('merge-base-vs-working', BOTH), lines('merge-base'), diff('merge-base-vs-working', NEW), lines('head')].map(needsMergeBase))
      .toEqual([true, true, true, false, false])
  })

  it('becomes the modes of a file tab', () => {
    expect(fileModesOf('head', 'split')).toEqual({ fileViewMode: 'head' })
    expect(fileModesOf('head-vs-staged', 'split')).toEqual({ fileViewMode: 'split-diff', fileDiffBase: 'head-vs-staged' })
    expect(fileModesOf('head-vs-staged', 'unified')).toEqual({ fileViewMode: 'unified-diff', fileDiffBase: 'head-vs-staged' })
  })
})
