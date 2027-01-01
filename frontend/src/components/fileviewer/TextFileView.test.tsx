import { create } from '@bufbuild/protobuf'
import { render } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { ReviewCommentSide, ReviewDraftCommentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { fakeDraftCommentsStore, shownFileView } from '~/test-support/fileReview'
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
          value={{
            workerId: () => 'w-1',
            draftComments: () => [okLines, oobLines, otherRef, diffComment],
            shownView: shownFileView('working'),
          }}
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
        value={{
          workerId: () => 'w-1',
          draftComments: () => [
            diff('new', 'head-vs-working', ReviewCommentSide.NEW),
            diff('old', 'head-vs-working', ReviewCommentSide.OLD),
            diff('both', 'head-vs-working', ReviewCommentSide.BOTH),
            diff('committed', 'merge-base-vs-head', ReviewCommentSide.NEW),
          ],
          shownView: shownFileView(view),
        }}
      >
        <TextFileView content={content} filePath="/repo/a.txt" totalSize={content.length} isTruncated={false} />
      </FileViewerCommentsContext.Provider>
    ))
    expect([...container.querySelectorAll('[data-comment-id]')].map(card => card.getAttribute('data-comment-id'))).toEqual(expected)
  })
})
