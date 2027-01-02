import type { SelectionCommentInput } from '~/components/common/selectionComment'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import { describe, expect, it } from 'vitest'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { createFileDiffCommentTargetResolver, createFileLinesCommentTargetResolver, SELECT_LINES_REFUSAL } from './fileCommentTargets'

const meta = () => ({ filePath: 'a.ts', workingDir: '/repo', diffBase: 'head-vs-working' })
const LINES = { startLine: 3, endLine: 4 }

/** A selection of whole lines, as a drag down the line numbers makes it. */
function lineInput(excerpt: Partial<SelectedLineExcerpt>): SelectionCommentInput {
  return {
    kind: 'lines',
    lineExcerpt: { lines: undefined, getText: () => 'text', language: 'ts', anchorRect: () => null, ...excerpt },
  } as SelectionCommentInput
}

describe('the target of a comment on a diff', () => {
  const resolve = createFileDiffCommentTargetResolver(meta)

  it.each([
    ['new lines', { lines: LINES }, { side: ReviewCommentSide.NEW, newStartLine: 3, newEndLine: 4, oldStartLine: 0, oldEndLine: 0 }],
    ['old lines', { lines: LINES, beforeChange: true }, { side: ReviewCommentSide.OLD, oldStartLine: 3, oldEndLine: 4, newStartLine: 0, newEndLine: 0 }],
    ['lines of both sides', { patch: true, oldLines: LINES, newLines: { startLine: 7, endLine: 7 } }, { side: ReviewCommentSide.BOTH, oldStartLine: 3, oldEndLine: 4, newStartLine: 7, newEndLine: 7 }],
  ])('describes %s', (_name, excerpt, value) => {
    expect(resolve(lineInput(excerpt))).toMatchObject({
      anchor: { target: { case: 'fileDiff', value: { ...meta(), ...value } } },
      quotedHunk: 'text',
    })
  })

  it.each([
    ['new lines', {}],
    ['old lines', { beforeChange: true }],
    ['the old side of both', { patch: true, newLines: LINES }],
    ['the new side of both', { patch: true, oldLines: LINES }],
  ])('refuses a selection without %s', (_name, excerpt) => {
    expect(resolve(lineInput(excerpt))).toEqual({ refusal: SELECT_LINES_REFUSAL })
  })
})

it('refuses a comment on a file without lines', () => {
  const resolve = createFileLinesCommentTargetResolver(meta)
  expect(resolve(lineInput({}))).toEqual({ refusal: SELECT_LINES_REFUSAL })
  expect(resolve(lineInput({ lines: LINES }))).toMatchObject({ anchor: { target: { case: 'fileLines', value: { ...meta(), ...LINES } } }, quotedHunk: 'text' })
})
