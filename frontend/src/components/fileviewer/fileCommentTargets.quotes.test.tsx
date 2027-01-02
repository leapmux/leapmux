import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileView } from '~/lib/anchorPlacement'
import { create } from '@bufbuild/protobuf'
import { render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { computeDiff } from '~/components/chat/diff/diffSearch'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { resolvedCommentTarget } from '~/components/common/selectionComment'
import { ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { resetPierreWorkerPoolForTests } from '~/lib/pierreWorkerPool'
import { extractSelectionExcerpt } from '~/lib/quoteUtils'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fileViewerComments } from '~/test-support/fileReview'
import { queryAllComposed, queryComposed } from '~/test-support/shadowDomQueries'
import { diffLineExcerpt, diffRows } from './diffLineSelection'
import { createFileDiffCommentTargetResolver, createFileLinesCommentTargetResolver } from './fileCommentTargets'
import { FileViewerCommentsContext } from './fileViewerComments'
import { TextFileView } from './TextFileView'
import { compareVersions, shownVersionDiff } from './versionDiff'
import { VersionDiffView } from './VersionDiffView'
import '~/test-support/preloadPierreSurface'

// Each test takes the quote from the code that writes it, and gives it back to the view that it came from. A card on an
// unchanged file must never say that its lines changed, whatever form the quote has.

const LEFT = 'package retry\n\nfunc delay(attempt int) int {\n\tdelay := base << min(attempt, 10)  \n\treturn delay\n}\n'
const RIGHT = 'package retry\n\nfunc delay(attempt int) int {\n\tceiling := min(base<<min(attempt, 10), limit)\n\treturn rand.N(ceiling + 1)\n}\n'
/** The same lines with other text in each one. */
const changed = (text: string) => text.replace(/\S+/g, 'x')

const encode = (text: string) => new TextEncoder().encode(text)
function diffOf(left: string, right: string) {
  const versions = compareVersions({ bytes: encode(left), truncated: false }, { bytes: encode(right), truncated: false })
  return shownVersionDiff(computeDiff(versions.input), versions)
}

type Layout = 'text' | 'unified' | 'split'

/** Mounts one view of both versions, and tells what it does with the card of a comment. */
async function mount(layout: Layout, init: { left?: string, right?: string, highlighted?: boolean } = {}) {
  const { left = LEFT, right = RIGHT, highlighted = true } = init
  if (!highlighted)
    vi.stubGlobal('Worker', undefined)
  const [versions, setVersions] = createSignal({ left, right })
  const [comments, setComments] = createSignal<ReviewDraftComment[]>([])
  const reportCards = vi.fn()
  const view: FileView = layout === 'text' ? 'working' : 'head-vs-working'
  const { container } = render(() => (
    <FileViewerCommentsContext.Provider value={{ ...fileViewerComments(view, { comments }), reportCards }}>
      {layout === 'text'
        ? <TextFileView content={encode(versions().right)} filePath="/repo/a.go" totalSize={encode(versions().right).length} />
        : <VersionDiffView shown={diffOf(versions().left, versions().right)} view={layout} filePath="/repo/a.go" readLimit={1e6} readiness={createRenderReadinessScope()} />}
    </FileViewerCommentsContext.Provider>
  ))
  if (highlighted) {
    await settleWorkerReplies()
    await waitFor(() => expect(queryComposed(container, 'diffs-container[data-pierre-highlighted="true"]')).not.toBeNull())
  }
  const meta = () => ({ filePath: 'a.go', workingDir: '/repo', diffBase: view })
  const resolve = layout === 'text' ? createFileLinesCommentTargetResolver(meta) : createFileDiffCommentTargetResolver(meta)
  /** The place of the card for a comment on `target`, now and after every line of both versions changed. */
  const placesOf = (target: SelectionCommentTarget) => {
    setComments([create(ReviewDraftCommentSchema, { id: 'c-1', body: 'note', anchor: target.anchor, quotedHunk: target.quotedHunk })])
    const places = () => reportCards.mock.lastCall![1].get('comment:c-1') as string
    const before = places()
    setVersions({ left: changed(left), right: changed(right) })
    return [before, places()]
  }
  return { container, resolve, placesOf }
}

/** The text node of a row at an offset in its text, for the end of a range. */
function pointIn(row: Element, offset: number): [Node, number] {
  const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT)
  let rest = offset
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const { length } = node.textContent!
    if (rest <= length)
      return [node, rest]
    rest -= length
  }
  return [row, row.childNodes.length]
}

/** The target of a comment on the text from one row to another one. Undefined when the selection cannot have a comment. */
function targetOfText({ container, resolve }: Awaited<ReturnType<typeof mount>>, from: [string, number], to: [string, number]) {
  const rowOf = (selector: string) => {
    const row = queryAllComposed(container, selector)[0]
    expect(row, selector).toBeDefined()
    return row!
  }
  const range = document.createRange()
  range.setStart(...pointIn(rowOf(from[0]), from[1]))
  range.setEnd(...pointIn(rowOf(to[0]), to[1]))
  const excerpt = extractSelectionExcerpt(window.getSelection()!, container, [range])
  return resolvedCommentTarget(resolve({ kind: 'text', ranges: [range], excerpt, container }))
}

const row = (line: number) => `[data-line="${line}"][data-line-type="context"]`
const added = (line: number) => `[data-line="${line}"][data-line-type="change-addition"]`
const removed = (line: number) => `[data-line="${line}"][data-line-type="change-deletion"]`
const onLeft = (line: number) => `[data-deletions] [data-line="${line}"]`
const onRight = (line: number) => `[data-additions] [data-line="${line}"]`

describe('a card on an unchanged file', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    resetPierreWorkerPoolForTests()
  })

  it.each<[string, Layout, [string, number], [string, number], string]>([
    ['a part of a line', 'text', [row(4), 1], [row(4), 8], 'ceiling'],
    ['the end of a line and the start of the next one', 'text', [row(3), 24], [row(4), 8], 'int {\n\tceiling'],
    ['a selection that starts after the last character of a line', 'text', [row(3), 29], [row(4), 8], '\n\tceiling'],
    ['a selection that ends before the first character of a line', 'text', [row(3), 0], [row(4), 0], 'func delay(attempt int) int {\n'],
    ['a selection with an empty line', 'text', [row(1), 8], [row(3), 4], 'retry\n\nfunc'],
    ['a part of an added line', 'unified', [added(4), 1], [added(4), 8], 'ceiling'],
    ['removed lines', 'unified', [removed(4), 1], [removed(5), 7], 'delay := base << min(attempt, 10)  \n\treturn'],
    ['parts of an unchanged, a removed, and an added line', 'unified', [row(3), 24], [added(4), 8], ' int {\n-\tdelay := base << min(attempt, 10)  \n-\treturn delay\n+\tceiling'],
    ['the left side', 'split', [onLeft(3), 24], [onLeft(4), 6], 'int {\n\tdelay'],
    ['the right side', 'split', [onRight(3), 24], [onRight(4), 8], 'int {\n\tceiling'],
    ['a patch from the left side to the right side', 'split', [onLeft(3), 24], [onRight(6), 1], ' package retry\n \n func delay(attempt int) int {\n-\tdelay := base << min(attempt, 10)  \n-\treturn delay\n+\tceiling := min(base<<min(attempt, 10), limit)\n+\treturn rand.N(ceiling + 1)\n }'],
  ])('keeps its place without a badge for %s in the %s view', async (_name, layout, from, to, quote) => {
    const view = await mount(layout)
    const target = targetOfText(view, from, to)!
    expect(target.quotedHunk).toBe(quote)
    expect(view.placesOf(target)).toEqual(['placed', 'moved'])
  })

  it('keeps its place for a selection over both sides that leaves out the middle of a line', async () => {
    const view = await mount('split')
    const target = targetOfText(view, [onLeft(3), 20], [onRight(3), 4])!
    expect(target.quotedHunk).toContain('\n\nfunc…nt) int {\n')
    expect(view.placesOf(target)).toEqual(['placed', 'moved'])
  })

  it('keeps its place for a selection that ends on the right above the row where it starts on the left', async () => {
    const view = await mount('split')
    const target = targetOfText(view, [onLeft(4), 7], [onRight(3), 10])!
    expect(target.quotedHunk).toBe('package retry\n\nfunc delay…\n…:= base << min(attempt, 10)  \n\treturn delay\n}')
    expect(view.placesOf(target)).toEqual(['placed', 'moved'])
  })

  it.each<[string, Layout, string]>([
    ['text', 'text', '[data-line-num="4"]'],
    ['unified diff', 'unified', '[data-plain-diff-change="addition"][data-line-num="4"]'],
  ])('keeps its place for a selection in the plain rows of the %s', async (_name, layout, selector) => {
    const view = await mount(layout, { highlighted: false })
    const target = targetOfText(view, [selector, 1], [selector, 8])!
    expect(target.quotedHunk).toBe('ceiling')
    expect(view.placesOf(target)).toEqual(['placed', 'moved'])
  })

  it.each([['\n'], ['\r\n']])('keeps its place for whole lines of both sides, with the line end %j', async (lineEnd) => {
    const [left, right] = [LEFT, RIGHT].map(text => text.replaceAll('\n', lineEnd)) as [string, string]
    const view = await mount('unified', { left, right })
    const { diff, originalFile } = diffOf(left, right)
    const excerpt = diffLineExcerpt(diffRows(diff.hunks, originalFile), { start: 3, side: 'additions', end: 6, endSide: 'additions' }, 'go')!
    const lineExcerpt = { ...excerpt, getText: () => excerpt.text, anchorRect: () => null }
    const target = resolvedCommentTarget(view.resolve({ kind: 'lines', lineExcerpt }))!
    expect(target.quotedHunk.split('\n')).toHaveLength(6)
    expect(view.placesOf(target)).toEqual(['placed', 'moved'])
  })
})
