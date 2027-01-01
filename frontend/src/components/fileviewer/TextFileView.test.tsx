import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import { create } from '@bufbuild/protobuf'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ReviewCommentAnchorSchema, ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { createUnsavedComment } from '~/stores/unsavedComments'
import { fakeDraftCommentsStore, fileViewerComments } from '~/test-support/fileReview'
import { FileViewerCommentsContext } from './fileViewerComments'
import { TextFileView } from './TextFileView'

describe('TextFileView anchor-moved reporting', () => {
  it('reports out-of-range fileLines comments while skipping other versions and truncated lines', () => {
    const reportOverlayAnchors = vi.fn()
    const clearOverlayAnchors = vi.fn()
    const store = fakeDraftCommentsStore({ reportOverlayAnchors, clearOverlayAnchors })

    const okLines = create(ReviewDraftCommentSchema, {
      id: 'c-ok',
      body: 'ok',
      anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine: 2, endLine: 2 } } },
    })
    const oobLines = create(ReviewDraftCommentSchema, {
      id: 'c-oob',
      body: 'oob',
      anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine: 10, endLine: 12 } } },
    })
    const otherRef = create(ReviewDraftCommentSchema, {
      id: 'c-head',
      body: 'head',
      anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'head', startLine: 10, endLine: 10 } } },
    })
    const diffComment = create(ReviewDraftCommentSchema, {
      id: 'c-diff',
      body: 'diff',
      anchor: { target: { case: 'fileDiff', value: { filePath: 'a.txt', workingDir: '/repo', side: ReviewCommentSide.NEW, newStartLine: 99, newEndLine: 99 } } },
    })

    const [truncated, setTruncated] = createSignal(false)
    const content = new TextEncoder().encode('one\ntwo\nthree\n')
    const view = render(() => (
      <DraftCommentsContext.Provider value={store}>
        <FileViewerCommentsContext.Provider
          value={fileViewerComments('working', { comments: () => [okLines, oobLines, otherRef, diffComment] })}
        >
          <TextFileView
            content={content}
            filePath="/repo/a.txt"
            totalSize={content.length}
            isTruncated={truncated()}
          />
        </FileViewerCommentsContext.Provider>
      </DraftCommentsContext.Provider>
    ))

    const initialReport = reportOverlayAnchors.mock.lastCall?.[1] as Map<string, boolean>
    expect(initialReport.get('c-ok')).toBe(false)
    expect(initialReport.get('c-oob')).toBe(true)
    expect(initialReport.has('c-head')).toBe(false)
    // The right side of the diff is this version.
    expect(initialReport.get('c-diff')).toBe(true)

    // Truncated files omit lines beyond the loaded preview rather than flagging false positives.
    setTruncated(true)
    const truncatedReport = reportOverlayAnchors.mock.lastCall?.[1] as Map<string, boolean>
    expect(truncatedReport.get('c-ok')).toBe(false)
    expect(truncatedReport.has('c-oob')).toBe(false)

    view.unmount()
    expect(clearOverlayAnchors).toHaveBeenCalledOnce()
  })
})

describe('TextFileView draft comments', () => {
  const diff = (id: string, diffBase: string, side: ReviewCommentSide) => create(ReviewDraftCommentSchema, {
    id,
    workspaceId: 'ws-1',
    body: id,
    anchor: { target: { case: 'fileDiff', value: {
      filePath: 'a.txt',
      workingDir: '/repo',
      diffBase,
      side,
      ...(side === ReviewCommentSide.NEW ? {} : { oldStartLine: 2, oldEndLine: 2 }),
      ...(side === ReviewCommentSide.OLD ? {} : { newStartLine: 2, newEndLine: 2 }),
    } } },
  })

  it.each([
    ['working', ['new']],
    ['head', ['old', 'committed']],
    ['staged', []],
  ] as const)('shows in %s the comments of the diffs with that version', (view, expected) => {
    const content = new TextEncoder().encode('one\ntwo\nthree\n')
    const { container } = render(() => (
      <FileViewerCommentsContext.Provider
        value={fileViewerComments(view, { comments: () => [
          diff('new', 'head-vs-working', ReviewCommentSide.NEW),
          diff('old', 'head-vs-working', ReviewCommentSide.OLD),
          diff('both', 'head-vs-working', ReviewCommentSide.BOTH),
          diff('committed', 'merge-base-vs-head', ReviewCommentSide.NEW),
        ] })}
      >
        <TextFileView content={content} filePath="/repo/a.txt" totalSize={content.length} isTruncated={false} />
      </FileViewerCommentsContext.Provider>
    ))
    expect([...container.querySelectorAll('[data-comment-id]')].map(card => card.getAttribute('data-comment-id'))).toEqual(expected)
  })

  it('keeps the card of a comment when another one arrives in the plain rows', () => {
    vi.stubGlobal('Worker', undefined)
    try {
      const onLine = (id: string, line: number) => create(ReviewDraftCommentSchema, {
        id,
        workspaceId: 'ws-1',
        body: id,
        anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine: line, endLine: line } } },
      })
      const first = onLine('first', 1)
      const [comments, setComments] = createSignal([first])
      const content = new TextEncoder().encode('one\ntwo\nthree\n')
      const { container } = render(() => (
        <FileViewerCommentsContext.Provider value={fileViewerComments('working', { comments })}>
          <TextFileView content={content} filePath="/repo/a.txt" totalSize={content.length} />
        </FileViewerCommentsContext.Provider>
      ))
      const card = container.querySelector('[data-comment-id="first"]')
      expect(card).toBeInTheDocument()
      setComments([first, onLine('second', 3)])
      expect(container.querySelector('[data-comment-id="second"]')).toBeInTheDocument()
      expect(container.querySelector('[data-comment-id="first"]')).toBe(card)
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('marks the line of a saved comment, and not the line of the editor of a new one', () => {
    const anchorOn = (line: number) => create(ReviewCommentAnchorSchema, {
      target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine: line, endLine: line } },
    })
    const saved = create(ReviewDraftCommentSchema, { id: 'saved', body: 'saved', anchor: anchorOn(1) })
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open({ anchor: anchorOn(3), quotedHunk: 'three' })
    const content = new TextEncoder().encode('one\ntwo\nthree\n')
    const { container, getByTestId } = render(() => (
      <PreferencesProvider>
        <FileViewerCommentsContext.Provider value={fileViewerComments('working', { comments: () => [saved], newComment })}>
          <TextFileView content={content} filePath="/repo/a.txt" totalSize={content.length} />
        </FileViewerCommentsContext.Provider>
      </PreferencesProvider>
    ))
    expect(getByTestId('inline-comment-composer')).toBeInTheDocument()
    expect([...container.querySelectorAll('[data-commented-line]')].map(line => line.getAttribute('data-gutter-line-num'))).toEqual(['1'])
  })

  it('tells a line outside of the shown part from a lost one', () => {
    const onLine = (id: string, line: number) => create(ReviewDraftCommentSchema, {
      id,
      workspaceId: 'ws-1',
      body: id,
      anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine: line, endLine: line } } },
    })
    const report = vi.fn()
    const [isTruncated, setTruncated] = createSignal(true)
    render(() => (
      <FileViewerCommentsContext.Provider value={{ ...fileViewerComments('working', { comments: () => [onLine('before', 5), onLine('shown', 101), onLine('after', 900), onLine('damaged', 0)] }), reportCards: report }}>
        <TextFileView
          content={new Uint8Array()}
          lines={[{ num: 100, text: 'a' }, { num: 101, text: 'b' }]}
          filePath="/repo/a.txt"
          totalSize={5_000_000}
          isTruncated={isTruncated()}
        />
      </FileViewerCommentsContext.Provider>
    ))
    expect(Object.fromEntries(report.mock.lastCall![1])).toEqual({ 'comment:before': 'past', 'comment:shown': 'placed', 'comment:after': 'past', 'comment:damaged': 'missing' })
    setTruncated(false)
    expect(Object.fromEntries(report.mock.lastCall![1])).toEqual({ 'comment:before': 'missing', 'comment:shown': 'placed', 'comment:after': 'missing', 'comment:damaged': 'missing' })
  })
})
