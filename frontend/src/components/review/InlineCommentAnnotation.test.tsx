import type { LineAnnotation } from '@pierre/diffs'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftAttachment } from '~/generated/proto/leapmux/v1/git_pb'
import type { DraftCommentsStore, TargetAgentOption } from '~/stores/draftComments.store'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, For } from 'solid-js'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { ReadResultView } from '~/components/chat/results/ReadResultView'
import { createCardSlots, FileViewerCommentsContext } from '~/components/fileviewer/fileViewerComments'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  ReviewCommentAnchorSchema,
  ReviewCommentSide,
  ReviewDraftAttachmentSchema,
  ReviewDraftCommentSchema,
} from '~/generated/proto/leapmux/v1/git_pb'
import { setFindFilesRpcForTests } from '~/lib/completion/sources/mentionSource'
import { PIERRE_DIFF_UNSAFE_CSS, PIERRE_FILE_UNSAFE_CSS } from '~/lib/pierreUnsafeCss'
import { extractSelectionExcerpt, formatSelectionExcerpt } from '~/lib/quoteUtils'
import { serializePierreNodeText } from '~/lib/shadowDomSelection'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { createUnsavedComment } from '~/stores/unsavedComments'
import { deferred, settle } from '~/test-support/async'
import { hoverForTooltip } from '~/test-support/clipStub'
import { settleWorkerReplies } from '~/test-support/fakeWorker'
import { fakeDraftCommentsStore, fileViewerComments } from '~/test-support/fileReview'
import { pasteEvent } from '~/test-support/pasteEvent'
import { frontendRoot } from '~/test-support/sourceTree'
import {
  formatCommentRangeLabel,
  InlineCommentCard,
  InlineCommentSlotGroup,
  InlineNewCommentCard,
} from './InlineCommentAnnotation'

function makeFakeStore(overrides: Partial<DraftCommentsStore> = {}): DraftCommentsStore {
  return fakeDraftCommentsStore(overrides)
}

function makeDiffComment() {
  return create(ReviewDraftCommentSchema, {
    id: 'c-1',
    workspaceId: 'ws-1',
    body: 'Check the retry boundary here.',
    quotedHunk: '-old\n+new',
    anchor: {
      target: {
        case: 'fileDiff',
        value: {
          filePath: 'src/retry.ts',
          workingDir: '/repo',
          diffBase: 'merge-base-vs-working',
          side: ReviewCommentSide.BOTH,
          oldStartLine: 42,
          oldEndLine: 44,
          newStartLine: 42,
          newEndLine: 45,
        },
      },
    },
    attachments: [
      create(ReviewDraftAttachmentSchema, {
        id: 'att-img',
        filename: 'trace.png',
        mimeType: 'image/png',
        sizeBytes: 128n,
      }),
    ],
  })
}

describe('InlineCommentAnnotation', () => {
  afterEach(() => {
    setFindFilesRpcForTests(undefined)
    vi.restoreAllMocks()
  })

  it('formats range labels across diff, lines, quote, artifact, and chat anchors', () => {
    const both = makeDiffComment()
    expect(formatCommentRangeLabel(both)).toBe('Old 42–44 · New 42–45')

    const lines = create(ReviewDraftCommentSchema, {
      id: 'c-2',
      body: 'Note',
      anchor: {
        target: {
          case: 'fileLines',
          value: { filePath: 'a.ts', workingDir: '/repo', diffBase: 'working', startLine: 10, endLine: 10 },
        },
      },
    })
    expect(formatCommentRangeLabel(lines)).toBe('Line 10')
  })

  it('renders collapsible card, previews image attachments on demand, and deletes via store', async () => {
    const comment = makeDiffComment()
    const deleteComment = vi.fn().mockResolvedValue(undefined)
    const getAttachment = vi.fn().mockResolvedValue(create(ReviewDraftAttachmentSchema, {
      id: 'att-img',
      filename: 'trace.png',
      mimeType: 'image/png',
      sizeBytes: 4n,
      data: new Uint8Array([137, 80, 78, 71]),
    }))
    const origCreateObjectURL = URL.createObjectURL
    const origRevokeObjectURL = URL.revokeObjectURL
    URL.createObjectURL = vi.fn(() => 'blob:mock-trace')
    URL.revokeObjectURL = vi.fn()

    try {
      const store = makeFakeStore({ deleteComment, getAttachment })
      render(() => (
        <PreferencesProvider>
          <DraftCommentsContext.Provider value={store}>
            <InlineCommentCard workerId="w-1" comment={comment} />
          </DraftCommentsContext.Provider>
        </PreferencesProvider>
      ))

      expect(screen.getByTestId('inline-comment-range')).toHaveTextContent('Old 42–44 · New 42–45')
      await settleWorkerReplies()
      await waitFor(() => {
        expect(screen.getByTestId('inline-comment-body')).toHaveTextContent('Check the retry boundary here.')
      })

      // Click image attachment chip -> fetches bytes and renders preview.
      fireEvent.click(screen.getByTestId('comment-attachment-chip-att-img'))
      await waitFor(() => {
        expect(getAttachment).toHaveBeenCalledWith('w-1', 'c-1', 'att-img')
        expect(screen.getByTestId('comment-attachment-preview')).toBeInTheDocument()
      })

      // Collapse hides body.
      fireEvent.click(screen.getByTestId('inline-comment-toggle-collapse'))
      expect(screen.queryByTestId('inline-comment-body')).toBeNull()

      // Expand restores body.
      fireEvent.click(screen.getByTestId('inline-comment-toggle-collapse'))
      expect(screen.getByTestId('inline-comment-body')).toBeInTheDocument()

      // Delete calls store.
      fireEvent.click(screen.getByTestId('inline-comment-delete'))
      await waitFor(() => {
        expect(deleteComment).toHaveBeenCalledWith('w-1', 'c-1')
      })
    }
    finally {
      URL.createObjectURL = origCreateObjectURL
      URL.revokeObjectURL = origRevokeObjectURL
    }
  })

  it('swaps into DraftCommentEditor on Edit and cancels cleanly', () => {
    const comment = makeDiffComment()
    const store = makeFakeStore()
    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <InlineCommentCard workerId="w-1" comment={comment} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    expect(screen.getByTestId('draft-comment-editor')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByTestId('draft-comment-editor')).toBeNull()
    expect(screen.getByTestId('inline-comment-body')).toBeInTheDocument()
  })

  it('keeps an unsaved edit when the layout builds the card again, and never shows it on another comment', async () => {
    const [comment, other] = [makeDiffComment(), makeDiffComment()]
    other.id = 'another'
    other.body = 'Another note.'
    const store = makeFakeStore()
    const [shown, setShown] = createSignal(comment)
    const mount = () => render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <InlineCommentCard workerId="w-1" comment={shown()} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
    const field = async () => {
      await waitFor(() => expect(screen.getByTestId('draft-comment-editor').querySelector('[contenteditable="true"]')).toBeTruthy())
      return screen.getByTestId('draft-comment-editor').querySelector<HTMLElement>('.ProseMirror')!
    }
    const first = mount()
    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    const editor = await field()
    editor.dispatchEvent(pasteEvent({ data: { 'text/plain': 'Edited. ' } }))
    // A new editor takes text a moment before it can report it.
    const unsaved = store.unsavedComments.acquire({ kind: 'edit', workerId: 'w-1', commentId: comment.id })
    await waitFor(() => expect(unsaved.body()).toContain('Edited.'))
    first.unmount()

    mount()
    expect(await field()).toHaveTextContent('Edited.')
    setShown(other)
    await waitFor(() => expect(screen.getByTestId('inline-comment-body')).toHaveTextContent('Another note.'))
    expect(screen.queryByTestId('draft-comment-editor')).not.toBeInTheDocument()
    setShown(comment)
    expect(await field()).toHaveTextContent('Edited.')
  })

  /** The cards of one comment, such as the one in the plain lines and the one in the highlighted lines. */
  const mountCards = (store: DraftCommentsStore, count = 1) => render(() => (
    <PreferencesProvider>
      <DraftCommentsContext.Provider value={store}>
        <For each={Array.from({ length: count }, (_, index) => index)}>
          {() => <InlineCommentCard workerId="w-1" comment={makeDiffComment()} />}
        </For>
      </DraftCommentsContext.Provider>
    </PreferencesProvider>
  ))

  it('gives the focus to the card where the user started the edit, and not to another card of the same comment', async () => {
    mountCards(makeFakeStore(), 2)
    const [first, second] = screen.getAllByTestId('inline-comment-card')
    /** Waits until both editors are ready, so that each one had its chance to take the focus. */
    const focusedCard = async () => {
      await waitFor(() => {
        const editors = screen.getAllByTestId('draft-comment-editor')
        expect(editors).toHaveLength(2)
        for (const editor of editors)
          expect(editor.querySelector('[contenteditable="true"]')).toBeTruthy()
        expect(document.activeElement).not.toBe(document.body)
      })
      await settle()
      return document.activeElement?.closest('[data-testid="inline-comment-card"]')
    }
    fireEvent.click(within(second!).getByTestId('inline-comment-edit'))
    expect(await focusedCard()).toBe(second)

    fireEvent.click(within(second!).getByTestId('draft-comment-cancel'))
    fireEvent.click(within(first!).getByTestId('inline-comment-edit'))
    expect(await focusedCard()).toBe(first)
  })

  it('keeps the save of an edit when the layout builds the card again, and shows its failure', async () => {
    const save = deferred<never>()
    const editComment = vi.fn(() => save.promise)
    const store = makeFakeStore({ editComment })
    const first = mountCards(store)
    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    fireEvent.click(screen.getByTestId('draft-comment-submit'))
    expect(editComment).toHaveBeenCalledOnce()
    first.unmount()

    mountCards(store)
    expect(screen.getByTestId('draft-comment-submit')).toBeDisabled()
    expect(screen.getByTestId('inline-comment-delete')).toBeDisabled()
    fireEvent.click(screen.getByTestId('draft-comment-submit'))
    expect(editComment).toHaveBeenCalledOnce()
    save.reject(new Error('The Worker is offline.'))
    expect(await screen.findByRole('alert')).toHaveTextContent('The Worker is offline.')
    expect(screen.getByTestId('draft-comment-submit')).toBeEnabled()
  })

  it('shows the failure of a save once, in the open editor and on the collapsed card', async () => {
    mountCards(makeFakeStore({ editComment: vi.fn().mockRejectedValue(new Error('The Worker is offline.')) }))
    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    fireEvent.click(screen.getByTestId('draft-comment-submit'))
    await waitFor(() => expect(screen.getByTestId('draft-comment-error')).toHaveTextContent('The Worker is offline.'))
    expect(screen.getAllByRole('alert')).toHaveLength(1)
    fireEvent.click(screen.getByTestId('inline-comment-toggle-collapse'))
    expect(screen.queryByTestId('draft-comment-editor')).not.toBeInTheDocument()
    expect(screen.getByRole('alert')).toHaveTextContent('The Worker is offline.')
  })

  it('saves the files that the user adds and keeps in an edit', async () => {
    const editComment = vi.fn().mockResolvedValue(undefined)
    mountCards(makeFakeStore({ editComment }))
    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    const input = screen.getByTestId<HTMLInputElement>('draft-comment-file-input')
    Object.defineProperty(input, 'files', { value: [new File(['hello'], 'extra.txt', { type: 'text/plain' })] })
    fireEvent.change(input)
    await waitFor(() => expect(screen.getByTestId('attachment-pill')).toHaveTextContent('extra.txt'))
    fireEvent.click(screen.getByTestId('draft-comment-submit'))
    await waitFor(() => expect(screen.queryByTestId('draft-comment-editor')).not.toBeInTheDocument())
    expect(editComment).toHaveBeenCalledExactlyOnceWith('w-1', expect.objectContaining({ id: 'c-1' }), {
      body: 'Check the retry boundary here.',
      attachments: [expect.objectContaining({ filename: 'extra.txt', sizeBytes: 5n })],
      keepAttachmentIds: ['att-img'],
    })
  })

  it('keeps a delete that runs when the layout builds the card again', async () => {
    const removal = deferred<void>()
    const deleteComment = vi.fn(() => removal.promise)
    const store = makeFakeStore({ deleteComment })
    const first = mountCards(store)
    fireEvent.click(screen.getByTestId('inline-comment-delete'))
    first.unmount()

    mountCards(store)
    expect(screen.getByTestId('inline-comment-delete')).toBeDisabled()
    expect(screen.getByTestId('inline-comment-edit')).toBeDisabled()
    removal.reject(new Error('The Worker is offline.'))
    expect(await screen.findByRole('alert')).toHaveTextContent('The Worker is offline.')
    expect(deleteComment).toHaveBeenCalledOnce()
  })

  it('completes paths in the folder of the terminal for a comment on its output', async () => {
    const find = vi.fn()
    setFindFilesRpcForTests(find)
    const comment = makeDiffComment()
    comment.anchor = create(ReviewCommentAnchorSchema, { target: { case: 'terminal', value: { terminalId: 't-1', terminalTitle: 'zsh', workingDir: '/terminal', lineCount: 1 } } })
    render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={makeFakeStore({ resolvedTargetAgent: () => ({ agentId: 'agent', workerId: 'w-1', workingDir: '/agent' }) as TargetAgentOption })}>
          <InlineCommentCard workerId="w-1" comment={comment} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
    fireEvent.click(screen.getByTestId('inline-comment-edit'))
    const field = await waitFor(() => {
      const found = screen.getByTestId('draft-comment-editor').querySelector<HTMLElement>('[contenteditable="true"]')
      expect(found).toBeTruthy()
      return found!
    })
    field.focus()
    field.dispatchEvent(pasteEvent({ data: { 'text/plain': ' @file:' } }))
    await waitFor(() => expect(find).toHaveBeenCalledWith('w-1', expect.objectContaining({ rootPath: '/terminal' }), expect.anything()))
  })

  it('renders InlineNewCommentCard with target range label and controlled state', async () => {
    const find = vi.fn()
    setFindFilesRpcForTests(find)
    const target = {
      anchor: create(ReviewCommentAnchorSchema, {
        target: {
          case: 'fileLines',
          value: {
            filePath: 'a.ts',
            workingDir: '/repo',
            startLine: 12,
            endLine: 14,
          },
        },
      }),
      quotedHunk: 'code',
    } as SelectionCommentTarget
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open(target, { body: 'Initial draft' })
    const onSave = vi.fn(async () => true)
    render(() => (
      <PreferencesProvider>
        <InlineNewCommentCard
          workerId="w1"
          target={target}
          comment={newComment}
          onSave={onSave}
        />
      </PreferencesProvider>
    ))

    const pm = await waitFor(() => {
      const el = screen.getByTestId('draft-comment-editor').querySelector<HTMLElement>('.ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })
    pm.focus()
    pm.dispatchEvent(pasteEvent({ data: { 'text/plain': ' @file:' } }))
    await waitFor(() => expect(find).toHaveBeenCalledWith('w1', expect.objectContaining({ rootPath: '/repo' }), expect.anything()))
    expect(screen.getByTestId('inline-comment-composer-range')).toHaveTextContent('Lines 12–14')
    expect(screen.getByTestId('draft-comment-editor')).toHaveTextContent('Initial draft')
    fireEvent.click(screen.getByTestId('draft-comment-submit'))
    await waitFor(() => expect(newComment.target()).toBeUndefined())
    expect(onSave).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('Initial draft'), [])
  })

  it('says on the cards, and on no other one, that their lines changed', () => {
    vi.useFakeTimers()
    onTestFinished(() => void vi.useRealTimers())
    const comments = ['c-1', 'c-2'].map(id => create(ReviewDraftCommentSchema, { ...makeDiffComment(), id }))
    const [movedId, setMovedId] = createSignal<string>()
    const { container } = render(() => (
      <DraftCommentsContext.Provider value={makeFakeStore()}>
        <InlineCommentSlotGroup workerId="w-1" comments={comments} isMoved={id => id === movedId()} />
      </DraftCommentsContext.Provider>
    ))
    expect(screen.queryByTestId('anchor-moved')).not.toBeInTheDocument()
    setMovedId('c-2')
    const card = container.querySelector<HTMLElement>('[data-comment-id="c-2"]')!
    const badge = screen.getByTestId('anchor-moved')
    expect(card).toContainElement(badge)
    expect(badge).toHaveTextContent('Anchor moved')
    expect(badge).toHaveClass('badge', 'compact')
    expect(badge).toHaveAttribute('data-variant', 'warning')
    // A user without a mouse, or with a touch screen, gets the reason with the focus.
    expect(badge).toHaveProperty('tabIndex', 0)
    expect(hoverForTooltip(badge)).toHaveTextContent('These lines no longer hold the text that you selected.')
    fireEvent.click(within(card).getByTestId('inline-comment-toggle-collapse'))
    expect(screen.getByTestId('anchor-moved')).toBeInTheDocument()
    setMovedId(undefined)
    expect(screen.queryByTestId('anchor-moved')).not.toBeInTheDocument()
  })

  it('shows the quote of a card only while its lines hold another text, also in an open editor', () => {
    const comments = ['c-1', 'c-2'].map(id => create(ReviewDraftCommentSchema, { ...makeDiffComment(), id }))
    const [movedId, setMovedId] = createSignal<string>()
    const { container } = render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={makeFakeStore()}>
          <InlineCommentSlotGroup workerId="w-1" comments={comments} isMoved={id => id === movedId()} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
    expect(screen.queryByTestId('comment-quote')).not.toBeInTheDocument()
    setMovedId('c-2')
    const card = container.querySelector<HTMLElement>('[data-comment-id="c-2"]')!
    expect(screen.getByTestId('comment-quote').textContent).toBe('-old\n+new')
    expect(card).toContainElement(screen.getByTestId('comment-quote'))
    fireEvent.click(within(card).getByTestId('inline-comment-edit'))
    expect(within(card).getByTestId('draft-comment-editor')).toBeInTheDocument()
    expect(within(card).getByTestId('comment-quote')).toBeInTheDocument()
    fireEvent.click(within(card).getByTestId('inline-comment-toggle-collapse'))
    expect(screen.queryByTestId('comment-quote')).not.toBeInTheDocument()
    fireEvent.click(within(card).getByTestId('inline-comment-toggle-collapse'))
    setMovedId(undefined)
    expect(screen.queryByTestId('comment-quote')).not.toBeInTheDocument()
  })

  it('shows no empty quote for a moved comment without one', () => {
    const comment = create(ReviewDraftCommentSchema, { ...makeDiffComment(), quotedHunk: '' })
    render(() => (
      <DraftCommentsContext.Provider value={makeFakeStore()}>
        <InlineCommentSlotGroup workerId="w-1" comments={[comment]} isMoved={() => true} />
      </DraftCommentsContext.Provider>
    ))
    expect(screen.getByTestId('anchor-moved')).toBeInTheDocument()
    expect(screen.queryByTestId('comment-quote')).not.toBeInTheDocument()
  })

  it('builds its children only once inside InlineCommentSlotGroup', () => {
    let instantiations = 0
    function TrackedComposer() {
      instantiations += 1
      return <div data-testid="tracked-composer">Composer</div>
    }

    render(() => (
      <InlineCommentSlotGroup workerId="w-1" comments={[]}>
        <TrackedComposer />
      </InlineCommentSlotGroup>
    ))

    expect(screen.getByTestId('tracked-composer')).toBeInTheDocument()
    expect(instantiations).toBe(1)
  })

  it('skips inline comment card text and controls when dragging across PlainReadBody lines enclosing an annotation', async () => {
    const comment = create(ReviewDraftCommentSchema, {
      id: 'c-plain-read',
      workspaceId: 'ws-1',
      body: 'Do not copy this comment text.',
      anchor: {
        target: {
          case: 'fileLines',
          value: { filePath: 'sample.ts', workingDir: '/repo', diffBase: 'working', startLine: 11, endLine: 11 },
        },
      },
    })
    const store = makeFakeStore()
    const { container } = render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <ReadResultView
            lines={[
              { num: 10, text: 'const first = 1' },
              { num: 11, text: 'const middle = 2' },
              { num: 12, text: 'const last = 3' },
            ]}
            filePath="sample.ts"
            context={{ premeasureMode: true }}
            lineAnnotations={[{ lineNumber: 11 }]}
            renderAnnotationSlot={() => (
              <InlineCommentSlotGroup workerId="w-1" comments={[comment]} />
            )}
          />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    await settleWorkerReplies()
    const slotRow = container.querySelector<HTMLElement>('[data-annotation-slot]')
    expect(slotRow).not.toBeNull()
    expect(slotRow).toHaveAttribute('data-inline-comment-overlay', '')
    expect(slotRow).toHaveAttribute('data-selection-skip', '')
    expect(slotRow).toHaveAttribute('data-no-tap-select', '')
    expect(slotRow!.textContent).toContain('Line 11')

    const line10 = container.querySelector<HTMLElement>('[data-line-num="10"]')!
    const line12 = container.querySelector<HTMLElement>('[data-line-num="12"]')!
    const range = document.createRange()
    range.setStart(line10.firstChild!, 0)
    range.setEnd(line12.firstChild!, line12.firstChild!.textContent!.length)
    const sel = window.getSelection()!
    sel.removeAllRanges()
    sel.addRange(range)
    try {
      const excerpt = extractSelectionExcerpt(sel, container)
      const formatted = formatSelectionExcerpt(excerpt, false)
      expect(formatted).toBe('From @sample.ts (Line 10-12):\n\n```\nconst first = 1\nconst middle = 2\nconst last = 3\n```')
      expect(formatted).not.toContain('Line 11')
      expect(formatted).not.toContain('Do not copy this comment text.')
      expect(serializePierreNodeText(container)).toBe('const first = 1\nconst middle = 2\nconst last = 3')
    }
    finally {
      sel.removeAllRanges()
    }
  })

  it.each([['the plain lines', true], ['the highlighted lines', false]])('closes a new comment between %s when the user cancels it', async (_name, premeasureMode) => {
    const newComment = createUnsavedComment<SelectionCommentTarget>()
    newComment.open({
      anchor: create(ReviewCommentAnchorSchema, { target: { case: 'fileLines', value: { filePath: 'sample.ts', workingDir: '/repo', diffBase: 'working', startLine: 11, endLine: 11 } } }),
      quotedHunk: 'const middle = 2',
    } as SelectionCommentTarget)
    const Host = () => {
      const cards = createCardSlots({
        placeOf: () => 'placed',
        annotationOf: ({ lineNumber }): LineAnnotation => ({ lineNumber }),
        lineKeyOf: (_side, line) => line,
      })
      return (
        <ReadResultView
          lines={[{ num: 10, text: 'const first = 1' }, { num: 11, text: 'const middle = 2' }, { num: 12, text: 'const last = 3' }]}
          filePath="sample.ts"
          context={{ premeasureMode }}
          lineAnnotations={cards.annotations()}
          renderAnnotationSlot={cards.renderAnnotationSlot()}
        />
      )
    }
    const { container } = render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={makeFakeStore()}>
          <FileViewerCommentsContext.Provider value={fileViewerComments('working', { newComment })}><Host /></FileViewerCommentsContext.Provider>
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))
    await settleWorkerReplies()
    await waitFor(() => expect(container.querySelector('[contenteditable="true"]')).toBeTruthy())
    fireEvent.click(screen.getAllByTestId('draft-comment-cancel')[0]!)
    expect(screen.queryByTestId('inline-comment-composer')).not.toBeInTheDocument()
    expect(newComment.target()).toBeUndefined()
  })

  it('does not allocate a blob ObjectURL when unmounted before getAttachment resolves', async () => {
    let resolveAttachment!: (value: ReviewDraftAttachment) => void
    const getAttachment = vi.fn(() => new Promise<ReviewDraftAttachment>((resolve) => {
      resolveAttachment = resolve
    }))
    const createObjectUrlSpy = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:leaked')
    const store = makeFakeStore({ getAttachment })
    const comment = makeDiffComment()
    comment.attachments = [{
      $typeName: 'leapmux.v1.ReviewDraftAttachment',
      id: 'att-img',
      filename: 'shot.png',
      mimeType: 'image/png',
      sizeBytes: 4n,
      data: new Uint8Array(),
    }]

    const view = render(() => (
      <PreferencesProvider>
        <DraftCommentsContext.Provider value={store}>
          <InlineCommentCard workerId="w-1" comment={comment} />
        </DraftCommentsContext.Provider>
      </PreferencesProvider>
    ))

    fireEvent.click(screen.getByTestId('comment-attachment-chip-att-img'))
    view.unmount()
    resolveAttachment({
      $typeName: 'leapmux.v1.ReviewDraftAttachment',
      id: 'att-img',
      filename: 'shot.png',
      mimeType: 'image/png',
      sizeBytes: 4n,
      data: new Uint8Array([1, 2, 3, 4]),
    })
    await settleWorkerReplies()
    expect(createObjectUrlSpy).not.toHaveBeenCalled()
  })

  it('restores every codeSurfaceTheme-overridden app UI token inside inline comment overlays and keeps Pierre annotation rows untinted', () => {
    const codeSurfaceSource = readFileSync(
      join(frontendRoot, 'src', 'components', 'chat', 'syntaxTokenColors.css.ts'),
      'utf8',
    )
    const resetSource = readFileSync(
      join(frontendRoot, 'src', 'styles', 'appUiSurface.css.ts'),
      'utf8',
    )
    // Both kinds of cards between the lines of a file take the one reset.
    for (const path of ['review/InlineCommentAnnotation.css.ts', 'sidechat/SideChatCard.css.ts']) {
      const cssSource = readFileSync(join(frontendRoot, 'src', 'components', path), 'utf8')
      expect(cssSource, path).toContain('...appUiSurfaceReset')
    }
    const globalCssSource = readFileSync(
      join(frontendRoot, 'src', 'styles', 'global.css.ts'),
      'utf8',
    )

    // Every CSS variable repointed by `codeSurfaceTheme` must be restored by `appUiSurfaceReset`
    // so inline cards never inherit `--code-card` or mix opposite-polarity syntax tokens with app UI chrome.
    const codeSurfaceVars = [...codeSurfaceSource.matchAll(/'(--[a-z-]+)':/g)].map(m => m[1]!)
    expect(codeSurfaceVars).toContain('--card')
    for (const token of codeSurfaceVars)
      expect(resetSource, `appUiSurface.css.ts must restore ${token}`).toContain(`'${token}':`)

    // Every `--ui-*` token read by `appUiSurface.css.ts` must be published by `global.css.ts`.
    const uiTokensRead = [...new Set([...resetSource.matchAll(/var\((--ui-[a-z-]+)\)/g)].map(m => m[1]!))]
    expect(uiTokensRead.length).toBeGreaterThanOrEqual(10)
    for (const token of uiTokensRead)
      expect(globalCssSource, `global.css.ts must publish ${token}`).toContain(`'${token}':`)

    // Both Pierre File and FileDiff Shadow DOM stylesheets keep annotation rows on clean `--diffs-bg`.
    for (const css of [PIERRE_FILE_UNSAFE_CSS, PIERRE_DIFF_UNSAFE_CSS]) {
      expect(css).toContain('--diffs-annotation-bg: var(--diffs-bg);')
      expect(css).toContain('--diffs-computed-decoration-bg: var(--diffs-bg);')
      expect(css).toContain('--diffs-hover-mix-target: var(--diffs-bg);')
    }
  })
})
