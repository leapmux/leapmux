import type { DraftCommentEditorProps, DraftCommentSubmitPayload } from './DraftCommentEditor'
import type { ReviewDraftAttachment } from '~/generated/proto/leapmux/v1/git_pb'
import type { UnsavedCommentForm } from '~/stores/unsavedComments'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { createSignal, Show, untrack } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  ATTACHMENT_COUNT_WARNING,
  ATTACHMENT_READ_PENDING_WARNING,
  ATTACHMENT_SIZE_WARNING,
} from '~/components/chat/attachmentIngestion'
import { MAX_ATTACHMENTS_PER_ITEM, MAX_TOTAL_ATTACHMENT_SIZE } from '~/components/chat/attachments'
import { showWarnToast } from '~/components/common/Toast'
import { PreferencesProvider } from '~/context/PreferencesContext'
import {
  AgentCommandAvailability,
  AgentCommandKind,
  AgentCommandOrigin,
  AgentCommandSchema,
  AgentCommandSource,
  ListAgentCommandsResponseSchema,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { ReviewDraftAttachmentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { setCompletionMentionsProviderForTests } from '~/lib/completion/sources/mentionSource'
import { resetSkillSourceCacheForTests } from '~/lib/completion/sources/skillSource'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { OPEN_DIALOG_SELECTOR } from '~/lib/textInputBehavior'
import { createUnsavedComment } from '~/stores/unsavedComments'
import { deferred, settle } from '~/test-support/async'
import { DraftCommentEditor } from './DraftCommentEditor'

vi.mock('~/components/common/Toast', async (importActual) => {
  const actual = await importActual<typeof import('~/components/common/Toast')>()
  return {
    ...actual,
    showWarnToast: vi.fn(),
  }
})

const warnToast = vi.mocked(showWarnToast)

async function submitNothing(): Promise<void> {}

/** An editor whose host holds the unsaved comment, which starts with the saved text and the saved files. */
function HostedEditor(props: Omit<DraftCommentEditorProps, 'comment'> & { comment?: UnsavedCommentForm }) {
  const own = createUnsavedComment<true>()
  untrack(() => own.open(true, { body: props.initialMarkdown ?? '', keptAttachmentIds: (props.existingAttachments ?? []).map(({ id }) => id) }))
  return <DraftCommentEditor {...props} comment={props.comment ?? own} />
}

function selectFiles(input: HTMLInputElement, files: File[]): void {
  Object.defineProperty(input, 'files', { value: files, configurable: true })
  fireEvent.change(input)
}

function makeExistingAttachment(
  id: string,
  filename: string,
  mimeType: string,
  sizeBytes = 128n,
): ReviewDraftAttachment {
  return create(ReviewDraftAttachmentSchema, { id, filename, mimeType, sizeBytes })
}

/** Paste plain text into the mounted ProseMirror editor so its real document and markdown callbacks update. */
function pasteTextIntoEditor(editorHost: HTMLElement, text: string): void {
  const pm = editorHost.querySelector('.ProseMirror') as HTMLElement
  expect(pm).toBeTruthy()
  pm.focus()
  const clipboardData = {
    getData: (type: string) => (type === 'text/plain' ? text : ''),
    items: [],
    files: [],
    types: ['text/plain'],
  }
  const event = new Event('paste', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'clipboardData', { value: clipboardData })
  pm.dispatchEvent(event)
}

beforeEach(() => {
  warnToast.mockReset()
})

afterEach(() => {
  resetSkillSourceCacheForTests()
  setCompletionMentionsProviderForTests(undefined)
})

describe('DraftCommentEditor', () => {
  it('blocks empty and whitespace-only bodies and cancels immediately on clean Escape', async () => {
    const onSubmit = vi.fn()
    const onCancel = vi.fn()
    const parentEscape = vi.fn()

    const { getByTestId, unmount } = render(() => (
      <PreferencesProvider>
        <div onKeyDown={e => e.key === 'Escape' && parentEscape()}>
          <HostedEditor
            mode="create"
            onSubmit={onSubmit}
            onCancel={onCancel}
          />
        </div>
      </PreferencesProvider>
    ))

    const editorHost = await waitFor(() => getByTestId('draft-comment-editor'))
    const pm = await waitFor(() => {
      const el = editorHost.querySelector('.ProseMirror') as HTMLElement | null
      expect(el).toBeTruthy()
      return el!
    })

    expect(getByTestId('draft-comment-submit')).toBeDisabled()
    expect(getByTestId('draft-comment-submit')).toHaveTextContent('Add Comment')

    // Pressing Cmd+Enter while empty does not submit.
    fireEvent.keyDown(pm, { key: 'Enter', metaKey: true })
    expect(onSubmit).not.toHaveBeenCalled()

    // The Escape of an input method only ends its composition.
    fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape', isComposing: true })
    expect(onCancel).not.toHaveBeenCalled()
    parentEscape.mockClear()

    // Clean Escape cancels immediately without bubbling to parent.
    fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(parentEscape).not.toHaveBeenCalled()
    unmount()

    // Whitespace-only input keeps submit disabled and refuses Cmd+Enter.
    const onWhitespaceSubmit = vi.fn()
    const { getByTestId: getWs } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          initialMarkdown="   "
          onSubmit={onWhitespaceSubmit}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))
    const wsPm = await waitFor(() => {
      const el = getWs('draft-comment-editor').querySelector('.ProseMirror') as HTMLElement | null
      expect(el).toBeTruthy()
      return el!
    })
    expect(getWs('draft-comment-submit')).toBeDisabled()
    fireEvent.keyDown(wsPm, { key: 'Enter', metaKey: true })
    expect(onWhitespaceSubmit).not.toHaveBeenCalled()
  })

  it('types Markdown, attaches PNG and PDF files, inserts a newline on Enter, and submits on Cmd+Enter and Ctrl+Enter', async () => {
    // The editor stays open, because nothing was sent.
    const onSubmit = vi.fn(async (_payload: DraftCommentSubmitPayload) => false)

    const { getByTestId, getAllByTestId } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          onSubmit={onSubmit}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))

    const editorHost = await waitFor(() => getByTestId('draft-comment-editor'))
    const pm = await waitFor(() => {
      const el = editorHost.querySelector('.ProseMirror') as HTMLElement | null
      expect(el).toBeTruthy()
      return el!
    })

    // Type Markdown content into the editor.
    pasteTextIntoEditor(editorHost, '**Bold** and `code`')
    await waitFor(() => expect(getByTestId('draft-comment-submit')).not.toBeDisabled())

    // Plain Enter inserts a newline instead of submitting.
    fireEvent.keyDown(pm, { key: 'Enter', keyCode: 13 })
    expect(onSubmit).not.toHaveBeenCalled()
    pasteTextIntoEditor(editorHost, 'Second line')
    await waitFor(() => expect(pm.textContent).toContain('Second line'))

    // Attach both PNG and PDF files.
    const pngFile = new File([new Uint8Array([137, 80, 78, 71])], 'diagram.png', { type: 'image/png' })
    const pdfFile = new File(['%PDF-1.4\n'], 'design.pdf', { type: 'application/pdf' })
    selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [pngFile, pdfFile])

    await waitFor(() => expect(getAllByTestId('attachment-pill')).toHaveLength(2))
    const pillTexts = getAllByTestId('attachment-pill').map(el => el.textContent ?? '')
    expect(pillTexts.some(t => t.includes('diagram.png'))).toBe(true)
    expect(pillTexts.some(t => t.includes('design.pdf'))).toBe(true)

    // Cmd+Enter submits Markdown + PNG & PDF attachments.
    fireEvent.keyDown(pm, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    const firstPayload = onSubmit.mock.calls[0]![0]
    expect(firstPayload.body).toContain('**Bold**')
    expect(firstPayload.body).toContain('`code`')
    expect(firstPayload.body).toContain('\n')
    expect(firstPayload.body).toContain('Second line')
    expect(firstPayload.keepAttachmentIds).toEqual([])
    expect(firstPayload.newAttachments.map((a: { filename: string, mimeType: string }) => ({
      filename: a.filename,
      mimeType: a.mimeType,
    }))).toEqual([
      { filename: 'diagram.png', mimeType: 'image/png' },
      { filename: 'design.pdf', mimeType: 'application/pdf' },
    ])

    // Ctrl+Enter also submits.
    fireEvent.keyDown(pm, { key: 'Enter', ctrlKey: true })
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(2))
  })

  it('switches edit mode from comment A to comment B without leaking text, kept IDs, or new attachments', async () => {
    const commentA = {
      id: 'comment-a',
      body: 'Comment A original',
      attachments: [makeExistingAttachment('att-a', 'a.png', 'image/png')],
    }
    const commentB = {
      id: 'comment-b',
      body: 'Comment B original',
      attachments: [makeExistingAttachment('att-b', 'b.pdf', 'application/pdf')],
    }
    const [active, setActive] = createSignal(commentA)
    const onSubmit = vi.fn()

    const { getByTestId, queryAllByTestId } = render(() => (
      <PreferencesProvider>
        <Show when={active()} keyed>
          {comment => (
            <HostedEditor
              mode="edit"
              initialMarkdown={comment.body}
              existingAttachments={comment.attachments}
              onSubmit={onSubmit}
              onCancel={() => {}}
            />
          )}
        </Show>
      </PreferencesProvider>
    ))

    const editorHostA = await waitFor(() => getByTestId('draft-comment-editor'))
    await waitFor(() => expect(editorHostA.querySelector('.ProseMirror')).toHaveTextContent('Comment A original'))

    // Mutate Comment A: append text, remove kept att-a, and attach a new file.
    pasteTextIntoEditor(editorHostA, ' mutated')
    fireEvent.click(getByTestId('draft-comment-existing-attachment-remove'))
    expect(queryAllByTestId('draft-comment-existing-attachment')).toHaveLength(0)

    const leakFile = new File(['secret'], 'leak.txt', { type: 'text/plain' })
    selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [leakFile])
    await waitFor(() => expect(queryAllByTestId('attachment-pill')).toHaveLength(1))

    // Switch to Comment B without saving Comment A.
    setActive(commentB)

    await waitFor(() => expect(getByTestId('draft-comment-editor').querySelector('.ProseMirror')).toHaveTextContent('Comment B original'))
    expect(getByTestId('draft-comment-editor').querySelector('.ProseMirror')).not.toHaveTextContent('Comment A')
    expect(queryAllByTestId('attachment-pill')).toHaveLength(0)
    expect(queryAllByTestId('draft-comment-existing-attachment')).toHaveLength(1)
    expect(getByTestId('draft-comment-existing-attachment-preview')).toHaveTextContent('b.pdf')

    // Submitting Comment B emits only Comment B's original text and kept attachment.
    fireEvent.click(getByTestId('draft-comment-submit'))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit).toHaveBeenCalledWith({
      body: 'Comment B original',
      keepAttachmentIds: ['att-b'],
      newAttachments: [],
    })
  })

  it('blocks submission while attachment reads are pending and submits once reads finish', async () => {
    const onSubmit = vi.fn()
    const origReadAsArrayBuffer = FileReader.prototype.readAsArrayBuffer
    let finishRead: (() => void) | undefined

    FileReader.prototype.readAsArrayBuffer = function mockReadAsArrayBuffer(this: FileReader) {
      finishRead = () => {
        Object.defineProperty(this, 'result', {
          value: new Uint8Array([1, 2, 3, 4]).buffer,
          configurable: true,
        })
        this.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
      }
    }

    try {
      const { getByTestId } = render(() => (
        <PreferencesProvider>
          <HostedEditor
            mode="create"
            initialMarkdown="Pending read test"
            onSubmit={onSubmit}
            onCancel={() => {}}
          />
        </PreferencesProvider>
      ))

      await waitFor(() => expect(getByTestId('draft-comment-editor').querySelector('.ProseMirror')).toBeTruthy())

      const file = new File([new Uint8Array([1, 2, 3, 4])], 'slow.png', { type: 'image/png' })
      selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [file])
      await waitFor(() => expect(finishRead).toBeTypeOf('function'))

      // Attempting to submit while FileReader is still pending must block and show a warning toast.
      fireEvent.click(getByTestId('draft-comment-submit'))
      expect(onSubmit).not.toHaveBeenCalled()
      expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_READ_PENDING_WARNING)

      // Once the read resolves, the attachment appears and submission succeeds.
      finishRead!()
      await waitFor(() => expect(getByTestId('attachment-pill')).toHaveTextContent('slow.png'))

      fireEvent.click(getByTestId('draft-comment-submit'))
      await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
      expect(onSubmit.mock.calls[0]![0].newAttachments).toHaveLength(1)
      expect(onSubmit.mock.calls[0]![0].newAttachments[0].filename).toBe('slow.png')
    }
    finally {
      FileReader.prototype.readAsArrayBuffer = origReadAsArrayBuffer
    }
  })

  it('rejects more than 100 attachments and attachments exceeding 10 MiB with warning toasts', async () => {
    const existing99 = Array.from(
      { length: MAX_ATTACHMENTS_PER_ITEM - 1 },
      (_, i) => makeExistingAttachment(`att-${i}`, `file-${i}.txt`, 'text/plain', 10n),
    )

    const { getByTestId, queryAllByTestId, unmount } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="edit"
          initialMarkdown="Limit checks"
          existingAttachments={existing99}
          onSubmit={submitNothing}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => expect(getByTestId('draft-comment-editor').querySelector('.ProseMirror')).toBeTruthy())

    // Adding 2 files to 99 existing accepts the 100th and rejects the 101st with ATTACHMENT_COUNT_WARNING.
    const f100 = new File(['ok'], 'hundredth.txt', { type: 'text/plain' })
    const f101 = new File(['too-many'], 'overflow.txt', { type: 'text/plain' })
    selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [f100, f101])

    await waitFor(() => expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_COUNT_WARNING))
    expect(queryAllByTestId('attachment-pill')).toHaveLength(1)
    expect(getByTestId('attachment-pill')).toHaveTextContent('hundredth.txt')
    unmount()

    // Reject a file that pushes combined size over 10 MiB with ATTACHMENT_SIZE_WARNING.
    warnToast.mockClear()
    const { getByTestId: getSizeId, queryAllByTestId: querySizeAll } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          initialMarkdown="Size check"
          onSubmit={submitNothing}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getSizeId('draft-comment-editor').querySelector('.ProseMirror')).toBeTruthy())

    const oversized = new File(['x'], 'huge.bin', { type: 'application/octet-stream' })
    Object.defineProperty(oversized, 'size', { value: MAX_TOTAL_ATTACHMENT_SIZE + 1 })
    selectFiles(getSizeId('draft-comment-file-input') as HTMLInputElement, [oversized])

    await waitFor(() => expect(warnToast).toHaveBeenCalledWith(ATTACHMENT_SIZE_WARNING))
    expect(querySizeAll('attachment-pill')).toHaveLength(0)
  })

  it('distinguishes clean Escape from text-dirty and attachment-dirty Escape in edit mode without bubbling', async () => {
    const existing = [makeExistingAttachment('att-1', 'shot.png', 'image/png')]

    // 1. Clean edit mode cancels immediately on Escape.
    const onCancelClean = vi.fn()
    const parentEscape = vi.fn()
    const { getByTestId: getClean, queryByTestId: queryClean, unmount: unmountClean } = render(() => (
      <PreferencesProvider>
        <div onKeyDown={e => e.key === 'Escape' && parentEscape()}>
          <HostedEditor
            mode="edit"
            initialMarkdown="Original note"
            existingAttachments={existing}
            onSubmit={submitNothing}
            onCancel={onCancelClean}
          />
        </div>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getClean('draft-comment-editor').querySelector('.ProseMirror')).toHaveTextContent('Original note'))

    fireEvent.keyDown(getClean('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancelClean).toHaveBeenCalledTimes(1)
    expect(queryClean('draft-comment-discard-confirm')).toBeNull()
    expect(parentEscape).not.toHaveBeenCalled()
    unmountClean()

    // 2. Removing a kept attachment (text unchanged) marks edit mode dirty and shows inline discard confirmation.
    const onCancelRemoved = vi.fn()
    const { getByTestId: getRemoved, queryByTestId: queryRemoved, unmount: unmountRemoved } = render(() => (
      <PreferencesProvider>
        <div onKeyDown={e => e.key === 'Escape' && parentEscape()}>
          <HostedEditor
            mode="edit"
            initialMarkdown="Original note"
            existingAttachments={existing}
            onSubmit={submitNothing}
            onCancel={onCancelRemoved}
          />
        </div>
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getRemoved('draft-comment-editor').querySelector('.ProseMirror')).toHaveTextContent('Original note'))

    fireEvent.click(getRemoved('draft-comment-existing-attachment-remove'))
    fireEvent.keyDown(getRemoved('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancelRemoved).not.toHaveBeenCalled()
    expect(parentEscape).not.toHaveBeenCalled()
    expect(getRemoved('draft-comment-discard-confirm')).toHaveTextContent('Discard unsaved changes?')
    // The question is part of the editor. A dialog would stop Back and the keys of a viewer.
    expect(within(getRemoved('draft-comment-discard-confirm')).getByRole('alert')).toHaveTextContent('Discard unsaved changes?')
    expect(document.querySelector(OPEN_DIALOG_SELECTOR)).toBeNull()

    // Second Escape dismisses the confirmation bar and stays in edit mode.
    fireEvent.keyDown(getRemoved('draft-comment-editor-form'), { key: 'Escape' })
    expect(queryRemoved('draft-comment-discard-confirm')).toBeNull()
    expect(onCancelRemoved).not.toHaveBeenCalled()

    // Escape + Keep Editing dismisses; Escape + Discard invokes onCancel.
    fireEvent.keyDown(getRemoved('draft-comment-editor-form'), { key: 'Escape' })
    fireEvent.click(getRemoved('draft-comment-keep-editing'))
    expect(queryRemoved('draft-comment-discard-confirm')).toBeNull()

    fireEvent.keyDown(getRemoved('draft-comment-editor-form'), { key: 'Escape' })
    fireEvent.click(getRemoved('draft-comment-discard'))
    expect(onCancelRemoved).toHaveBeenCalledTimes(1)
    unmountRemoved()

    // 3. Adding a new attachment in edit mode (text unchanged) also marks it dirty on Escape.
    const onCancelAdded = vi.fn()
    const { getByTestId: getAdded, unmount: unmountAdded } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="edit"
          initialMarkdown="Original note"
          existingAttachments={existing}
          onSubmit={submitNothing}
          onCancel={onCancelAdded}
        />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getAdded('draft-comment-editor').querySelector('.ProseMirror')).toHaveTextContent('Original note'))

    const extra = new File(['extra'], 'extra.txt', { type: 'text/plain' })
    selectFiles(getAdded('draft-comment-file-input') as HTMLInputElement, [extra])
    await waitFor(() => expect(getAdded('attachment-pill')).toHaveTextContent('extra.txt'))

    fireEvent.keyDown(getAdded('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancelAdded).not.toHaveBeenCalled()
    expect(getAdded('draft-comment-discard-confirm')).toBeInTheDocument()
    unmountAdded()

    // 4. Modifying text in edit mode marks it dirty and shows inline discard confirmation on Escape.
    const onCancelTextDirty = vi.fn()
    const comment = createUnsavedComment<true>()
    comment.open(true, { body: 'Original note', keptAttachmentIds: ['att-1'] })
    const { getByTestId: getTextDirty } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="edit"
          initialMarkdown="Original note"
          existingAttachments={existing}
          comment={comment}
          onSubmit={submitNothing}
          onCancel={onCancelTextDirty}
        />
      </PreferencesProvider>
    ))
    const textDirtyHost = await waitFor(() => getTextDirty('draft-comment-editor'))
    await waitFor(() => expect(textDirtyHost.querySelector('.ProseMirror')).toHaveTextContent('Original note'))
    pasteTextIntoEditor(textDirtyHost, ' edited')
    await waitFor(() => expect(comment.body()).toContain('edited'))

    fireEvent.keyDown(getTextDirty('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancelTextDirty).not.toHaveBeenCalled()
    expect(getTextDirty('draft-comment-discard-confirm')).toBeInTheDocument()
  })

  it('supports edit mode with existing attachments, preview callback, removal, and adding new files', async () => {
    const existing = [
      makeExistingAttachment('att-1', 'shot.png', 'image/png', 128n),
      makeExistingAttachment('att-2', 'trace.log', 'text/plain', 64n),
    ]
    const onSubmit = vi.fn()
    const onPreview = vi.fn()

    const { getByTestId, getAllByTestId } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="edit"
          initialMarkdown="Original note"
          existingAttachments={existing}
          onPreviewExistingAttachment={onPreview}
          onSubmit={onSubmit}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))

    await waitFor(() => expect(getByTestId('draft-comment-editor')).toBeTruthy())
    expect(getByTestId('draft-comment-submit')).toHaveTextContent('Save')

    // Preview first existing attachment
    const previews = getAllByTestId('draft-comment-existing-attachment-preview')
    expect(previews).toHaveLength(2)
    fireEvent.click(previews[0]!)
    expect(onPreview).toHaveBeenCalledWith(existing[0])

    // Remove first existing attachment
    const removes = getAllByTestId('draft-comment-existing-attachment-remove')
    fireEvent.click(removes[0]!)
    expect(getAllByTestId('draft-comment-existing-attachment')).toHaveLength(1)

    // Attach a new file via hidden file input
    const file = new File(['hello'], 'extra.txt', { type: 'text/plain' })
    selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [file])

    await waitFor(() => expect(getByTestId('attachment-pill')).toHaveTextContent('extra.txt'))

    // Submit should preserve att-2 in keepAttachmentIds and include extra.txt in newAttachments
    fireEvent.click(getByTestId('draft-comment-submit'))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    const payload = onSubmit.mock.calls[0]![0]
    expect(payload.body).toBe('Original note')
    expect(payload.keepAttachmentIds).toEqual(['att-2'])
    expect(payload.newAttachments).toHaveLength(1)
    expect(payload.newAttachments[0].filename).toBe('extra.txt')
  })

  it('preserves editor text on Cmd+Enter when async onSubmit returns false or rejects', async () => {
    const onSubmitFalse = vi.fn(async () => false)
    const { getByTestId, unmount } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          onSubmit={onSubmitFalse}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))
    const editorHost = await waitFor(() => getByTestId('draft-comment-editor'))
    const prose = await waitFor(() => {
      const el = editorHost.querySelector('.ProseMirror') as HTMLElement | null
      expect(el).toBeTruthy()
      return el!
    })
    pasteTextIntoEditor(editorHost, 'Keep me on failure')
    await waitFor(() => expect(getByTestId('draft-comment-submit')).not.toBeDisabled())
    fireEvent.keyDown(prose, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(onSubmitFalse).toHaveBeenCalledOnce())
    expect(prose).toHaveTextContent('Keep me on failure')
    unmount()

    const onSubmitReject = vi.fn(async () => {
      throw new Error('save failed')
    })
    const second = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          onSubmit={onSubmitReject}
          onCancel={() => {}}
        />
      </PreferencesProvider>
    ))
    const editorHost2 = await waitFor(() => second.getByTestId('draft-comment-editor'))
    const prose2 = await waitFor(() => {
      const el = editorHost2.querySelector('.ProseMirror') as HTMLElement | null
      expect(el).toBeTruthy()
      return el!
    })
    pasteTextIntoEditor(editorHost2, 'Keep me on reject')
    await waitFor(() => expect(second.getByTestId('draft-comment-submit')).not.toBeDisabled())
    fireEvent.keyDown(prose2, { key: 'Enter', metaKey: true })
    await waitFor(() => expect(onSubmitReject).toHaveBeenCalledOnce())
    expect(prose2).toHaveTextContent('Keep me on reject')
  })

  it('takes no file and asks nothing at Escape while a save runs, and does both after the save failed', async () => {
    const save = deferred<boolean>()
    const comment = createUnsavedComment<true>()
    comment.open(true, { body: 'Name this limit.' })
    const onCancel = vi.fn()
    const { getByTestId, queryByTestId } = render(() => (
      <PreferencesProvider>
        <HostedEditor mode="create" comment={comment} onSubmit={() => save.promise} onCancel={onCancel} />
      </PreferencesProvider>
    ))
    await waitFor(() => expect(getByTestId('draft-comment-editor').querySelector('[contenteditable="true"]')).toBeTruthy())
    const addFile = () => selectFiles(getByTestId('draft-comment-file-input') as HTMLInputElement, [new File(['hello'], 'note.txt', { type: 'text/plain' })])
    const escape = () => fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape' })
    fireEvent.click(getByTestId('draft-comment-submit'))
    expect(comment.submitting()).toBe(true)
    addFile()
    escape()
    // The read of a file ends in a later task.
    await settle()
    await settle()
    expect(comment.attachments()).toEqual([])
    expect(queryByTestId('draft-comment-discard-confirm')).toBeNull()

    save.reject(new Error('The Worker is offline.'))
    await waitFor(() => expect(comment.submitting()).toBe(false))
    addFile()
    await waitFor(() => expect(comment.attachments().map(file => file.filename)).toEqual(['note.txt']))
    escape()
    expect(getByTestId('draft-comment-discard-confirm')).toBeInTheDocument()
    expect(onCancel).not.toHaveBeenCalled()
  })

  it('supports @, @skill:, :, and & completion without leading /, and closes completion on Escape before cancelling', async () => {
    await Promise.all([loadEmojiDataset(), loadEntityDataset()])
    const listCommandsRpc = vi.fn(async () => create(ListAgentCommandsResponseSchema, {
      commands: [
        create(AgentCommandSchema, {
          name: 'lint-fix',
          description: 'Fix lint issues',
          kind: AgentCommandKind.SKILL,
          source: AgentCommandSource.PROJECT,
          leadingText: '/lint-fix ',
          availability: AgentCommandAvailability.AVAILABLE,
          userInvocable: true,
        }),
      ],
      origin: AgentCommandOrigin.LIVE,
      triggerPrefixes: ['/'],
      revision: 1n,
    }))
    resetSkillSourceCacheForTests(listCommandsRpc)
    setCompletionMentionsProviderForTests(() => [
      { kind: 'memory', id: 'mem_review', label: 'Style Guide' },
    ])

    const onCancel = vi.fn()
    const { getByTestId, queryByTestId } = render(() => (
      <PreferencesProvider>
        <HostedEditor
          mode="create"
          completionTarget={() => ({ workerId: 'w-1', agentId: 'a-1', workingDir: '/repo' })}
          onSubmit={vi.fn()}
          onCancel={onCancel}
        />
      </PreferencesProvider>
    ))

    const editorHost = await waitFor(() => getByTestId('draft-comment-editor'))
    const pm = await waitFor(() => {
      const el = editorHost.querySelector<HTMLElement>('.ProseMirror')
      expect(el).toBeTruthy()
      return el!
    })

    // Leading `/` stays closed and does not fetch skills.
    pasteTextIntoEditor(editorHost, '/lint')
    await Promise.resolve()
    expect(screen.queryByRole('option')).toBeNull()
    expect(listCommandsRpc).not.toHaveBeenCalled()

    // `@` opens mention options, and Escape closes completion without cancelling or showing discard prompt.
    pasteTextIntoEditor(editorHost, 'x @Style')
    expect(await screen.findByRole('option', { name: /Style Guide/ })).toBeInTheDocument()
    const esc = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
    pm.dispatchEvent(esc)
    expect(esc.defaultPrevented).toBe(true)
    expect(onCancel).not.toHaveBeenCalled()
    expect(queryByTestId('draft-comment-discard-confirm')).toBeNull()
    await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

    // `@skill:`, `:`, and `&` all open options.
    pasteTextIntoEditor(editorHost, 'x @skill:lint')
    expect(await screen.findByRole('option', { name: /\/lint-fix/ })).toBeInTheDocument()
    pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

    pasteTextIntoEditor(editorHost, 'x :sm')
    expect(await screen.findByRole('option', { name: /:smile:/ })).toBeInTheDocument()
    pm.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true }))
    await waitFor(() => expect(screen.queryByRole('option')).toBeNull())

    pasteTextIntoEditor(editorHost, 'x &mid')
    expect(await screen.findByRole('option', { name: /&middot;/ })).toBeInTheDocument()
  })
})
