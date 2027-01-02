import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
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

describe('a comment on lines whose text changed', () => {
  const onLines = (startLine: number, endLine: number, quotedHunk: string) => create(ReviewDraftCommentSchema, {
    id: 'c-1',
    workspaceId: 'ws-1',
    body: 'A note',
    quotedHunk,
    anchor: { target: { case: 'fileLines', value: { filePath: 'a.txt', workingDir: '/repo', diffBase: 'working', startLine, endLine } } },
  })
  /** Mounts the view, and gives what it reports for the comment: to the drafts, and to the viewer. */
  function mount(comment: ReviewDraftComment, text: string, init: { isTruncated?: boolean } = {}) {
    const reportOverlayAnchors = vi.fn()
    const reportCards = vi.fn()
    const [content, setContent] = createSignal(new TextEncoder().encode(text))
    const { container } = render(() => (
      <DraftCommentsContext.Provider value={fakeDraftCommentsStore({ reportOverlayAnchors })}>
        <FileViewerCommentsContext.Provider value={{ ...fileViewerComments('working', { comments: () => [comment] }), reportCards }}>
          <TextFileView content={content()} filePath="/repo/a.txt" totalSize={content().length} isTruncated={init.isTruncated} />
        </FileViewerCommentsContext.Provider>
      </DraftCommentsContext.Provider>
    ))
    return {
      card: () => container.querySelector<HTMLElement>('[data-comment-id="c-1"]'),
      badge: () => container.querySelector('[data-testid="anchor-moved"]'),
      place: () => reportCards.mock.lastCall![1].get('comment:c-1') as string | undefined,
      movedInDrafts: () => reportOverlayAnchors.mock.lastCall![1].get('c-1') as boolean | undefined,
      setText: (next: string) => setContent(new TextEncoder().encode(next)),
    }
  }

  it('keeps the card at its line with a badge, and follows the file while it is open', () => {
    const view = mount(onLines(2, 2, 'two'), 'one\ntwo\nthree\n')
    expect(view.card()).toBeInTheDocument()
    expect(view.badge()).toBeNull()
    expect(view.movedInDrafts()).toBe(false)

    // Somebody adds a line above. The card stays below line 2, which is `one` now.
    view.setText('zero\none\ntwo\n')
    expect(view.place()).toBe('moved')
    expect(view.movedInDrafts()).toBe(true)
    expect(view.card()).toContainElement(view.badge() as HTMLElement)
    expect(view.badge()).toHaveTextContent('Anchor moved')

    view.setText('one\ntwo\nthree\n')
    expect(view.place()).toBe('placed')
    expect(view.movedInDrafts()).toBe(false)
    expect(view.badge()).toBeNull()
  })

  it('shows no badge for the last line of a cut read, which can lack its end', () => {
    const view = mount(onLines(3, 3, 'three'), 'one\ntwo\nthr', { isTruncated: true })
    expect(view.card()).toBeInTheDocument()
    expect(view.place()).toBe('placed')
    // Every line before it is complete.
    const moved = mount(onLines(2, 2, 'three'), 'one\ntwo\nthr', { isTruncated: true })
    expect(moved.place()).toBe('moved')
  })

  it('compares the whole text of a line that the display cuts in its middle', () => {
    const line = `${'a'.repeat(4000)}middle${'z'.repeat(4000)}`
    expect(mount(onLines(1, 1, line), `${line}\n`).place()).toBe('placed')
    // The user selected the line on the screen.
    expect(mount(onLines(1, 1, `${'a'.repeat(3000)}…${'z'.repeat(1000)}`), `${line}\n`).place()).toBe('placed')
    expect(mount(onLines(1, 1, `${'a'.repeat(3000)}…${'y'.repeat(1000)}`), `${line}\n`).place()).toBe('moved')
  })

  it('shows no badge in a part of the file without the first line of the comment', () => {
    const report = vi.fn()
    render(() => (
      <FileViewerCommentsContext.Provider value={{ ...fileViewerComments('working', { comments: () => [onLines(99, 101, 'x\na\nb')] }), reportCards: report }}>
        <TextFileView
          content={new Uint8Array()}
          lines={[{ num: 100, text: 'other' }, { num: 101, text: 'text' }, { num: 102, text: 'last' }]}
          filePath="/repo/a.txt"
          totalSize={5_000_000}
          isTruncated={true}
        />
      </FileViewerCommentsContext.Provider>
    ))
    expect(report.mock.lastCall![1].get('comment:c-1')).toBe('placed')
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
