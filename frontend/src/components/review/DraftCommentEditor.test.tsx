import { create } from '@bufbuild/protobuf'
import { fireEvent, render, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { ReviewDraftAttachmentSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { DraftCommentEditor } from './DraftCommentEditor'

describe('DraftCommentEditor', () => {
  it('renders create mode with disabled Add Comment button when empty and cancels immediately on Escape', async () => {
    const onSubmit = vi.fn()
    const onCancel = vi.fn()
    const parentEscape = vi.fn()

    const { getByTestId } = render(() => (
      <PreferencesProvider>
        <div onKeyDown={e => e.key === 'Escape' && parentEscape()}>
          <DraftCommentEditor
            mode="create"
            onSubmit={onSubmit}
            onCancel={onCancel}
          />
        </div>
      </PreferencesProvider>
    ))

    await waitFor(() => expect(getByTestId('draft-comment-editor')).toBeTruthy())
    expect(getByTestId('draft-comment-submit')).toBeDisabled()
    expect(getByTestId('draft-comment-submit')).toHaveTextContent('Add Comment')

    fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape' })
    expect(onCancel).toHaveBeenCalledTimes(1)
    expect(parentEscape).not.toHaveBeenCalled()
  })

  it('shows inline discard confirmation on Escape when dirty and stops propagation to parent', async () => {
    const onSubmit = vi.fn()
    const onCancel = vi.fn()
    const parentEscape = vi.fn()
    const [val, setVal] = createSignal('draft text')

    const { getByTestId, queryByTestId } = render(() => (
      <PreferencesProvider>
        <div onKeyDown={e => e.key === 'Escape' && parentEscape()}>
          <DraftCommentEditor
            mode="create"
            initialMarkdown=""
            value={val()}
            onValueChange={setVal}
            onSubmit={onSubmit}
            onCancel={onCancel}
          />
        </div>
      </PreferencesProvider>
    ))

    await waitFor(() => expect(getByTestId('draft-comment-editor')).toBeTruthy())
    fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape' })

    expect(onCancel).not.toHaveBeenCalled()
    expect(parentEscape).not.toHaveBeenCalled()
    expect(getByTestId('draft-comment-discard-confirm')).toBeInTheDocument()

    // Keep Editing dismisses confirmation
    fireEvent.click(getByTestId('draft-comment-keep-editing'))
    expect(queryByTestId('draft-comment-discard-confirm')).toBeNull()

    // Escape again + Discard invokes onCancel
    fireEvent.keyDown(getByTestId('draft-comment-editor-form'), { key: 'Escape' })
    fireEvent.click(getByTestId('draft-comment-discard'))
    expect(onCancel).toHaveBeenCalledTimes(1)
  })

  it('supports edit mode with existing attachments, preview callback, removal, and adding new files', async () => {
    const existing = [
      create(ReviewDraftAttachmentSchema, { id: 'att-1', filename: 'shot.png', mimeType: 'image/png', sizeBytes: 128n }),
      create(ReviewDraftAttachmentSchema, { id: 'att-2', filename: 'trace.log', mimeType: 'text/plain', sizeBytes: 64n }),
    ]
    const onSubmit = vi.fn()
    const onPreview = vi.fn()

    const { getByTestId, getAllByTestId } = render(() => (
      <PreferencesProvider>
        <DraftCommentEditor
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
    const input = getByTestId('draft-comment-file-input') as HTMLInputElement
    Object.defineProperty(input, 'files', { value: [file], configurable: true })
    fireEvent.change(input)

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
})
