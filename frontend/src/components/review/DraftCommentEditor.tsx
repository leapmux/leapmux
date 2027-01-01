import type { Component } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { EditorFocusRequest } from '~/components/chat/markdownEditor/MarkdownEditor'
import type { ReviewDraftAttachment } from '~/generated/proto/leapmux/v1/git_pb'
import type { CompletionConfig, CompletionTargetContext } from '~/lib/completion/types'
import FileIcon from 'lucide-solid/icons/file'
import FileImageIcon from 'lucide-solid/icons/file-image'
import Paperclip from 'lucide-solid/icons/paperclip'
import X from 'lucide-solid/icons/x'
import { createMemo, createSignal, For, onCleanup, Show, untrack, useContext } from 'solid-js'
import { ATTACHMENT_READ_PENDING_WARNING, createAttachmentIngestion } from '~/components/chat/attachmentIngestion'
import {
  ANY_FILE_ATTACHMENT_CAPABILITIES,
  clearAttachments,
  hasPendingAttachmentReads,
  isImageMimeType,
} from '~/components/chat/attachments'
import { AttachmentStrip } from '~/components/chat/AttachmentStrip'
import { createEditorBinding } from '~/components/chat/markdownEditor/editorBinding'
import { MarkdownEditor } from '~/components/chat/markdownEditor/MarkdownEditor'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Icon } from '~/components/common/Icon'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { randomUUID } from '~/lib/idGenerator'
import { hasOpenMenuPopover } from '~/lib/textInputBehavior'
import { utf8ByteLength } from '~/lib/validate'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { clippedText } from '~/styles/shared.css'
import * as styles from './DraftCommentEditor.css'

export interface DraftCommentSubmitPayload {
  body: string
  newAttachments: FileAttachment[]
  keepAttachmentIds: string[]
}

export interface DraftCommentEditorProps {
  mode: 'create' | 'edit'
  initialMarkdown?: string | undefined
  existingAttachments?: readonly ReviewDraftAttachment[] | undefined
  /** Controlled text value (optional; keeps inline state in parent Solid signals across overlay updates). */
  value?: string | undefined
  onValueChange?: ((markdown: string) => void) | undefined
  /** Controlled newly-attached files (optional). */
  attachments?: FileAttachment[] | undefined
  onAttachmentsChange?: ((next: FileAttachment[]) => void) | undefined
  /** Controlled kept existing attachment IDs in edit mode (optional). */
  keptAttachmentIds?: string[] | undefined
  onKeptAttachmentIdsChange?: ((next: string[]) => void) | undefined
  onPreviewExistingAttachment?: ((attachment: ReviewDraftAttachment) => void | Promise<void>) | undefined
  onSubmit: (payload: DraftCommentSubmitPayload) => boolean | void | Promise<boolean | void>
  onCancel: () => void
  disabled?: boolean | undefined
  submitting?: boolean | undefined
  error?: string | undefined
  submitLabel?: string | undefined
  minHeight?: number | undefined
  maxHeight?: number | undefined
  ariaLabel?: string | undefined
  autoFocus?: boolean | undefined
  /** Optional target context override for `@`/`:`/`&` completion (falls back to DraftCommentsContext). */
  completionTarget?: (() => CompletionTargetContext) | undefined
}

export const DraftCommentEditor: Component<DraftCommentEditorProps> = (props) => {
  const draftComments = useContext(DraftCommentsContext)
  const readKey = `draft-comment:${randomUUID()}`
  const initialText = untrack(() => props.value ?? props.initialMarkdown ?? '')
  const initialExistingIds = untrack(() => (props.existingAttachments ?? []).map(a => a.id))

  const [internalText, setInternalText] = createSignal(initialText)
  const [internalAttachments, setInternalAttachments] = createSignal<FileAttachment[]>([])
  const [internalKeptIds, setInternalKeptIds] = createSignal<string[]>(initialExistingIds)
  const [confirmDiscard, setConfirmDiscard] = createSignal(false)
  const [localSubmitting, setLocalSubmitting] = createSignal(false)

  let fileInputRef: HTMLInputElement | undefined
  let readEditorMarkdown: (() => string) | undefined
  let focusEditor: EditorFocusRequest | undefined
  let alive = true

  onCleanup(() => {
    alive = false
    clearAttachments(readKey)
  })

  const currentText = () => props.value !== undefined ? props.value : internalText()
  const setText = (next: string) => {
    if (props.value === undefined)
      setInternalText(next)
    props.onValueChange?.(next)
  }

  const currentAttachments = () => props.attachments !== undefined ? props.attachments : internalAttachments()
  const setAttachments = (next: FileAttachment[]) => {
    if (props.attachments === undefined)
      setInternalAttachments(next)
    props.onAttachmentsChange?.(next)
  }

  const currentKeptIds = () => props.keptAttachmentIds !== undefined ? props.keptAttachmentIds : internalKeptIds()
  const setKeptIds = (next: string[]) => {
    if (props.keptAttachmentIds === undefined)
      setInternalKeptIds(next)
    props.onKeptAttachmentIdsChange?.(next)
  }

  const keptExistingAttachments = createMemo(() => {
    const kept = new Set(currentKeptIds())
    return (props.existingAttachments ?? []).filter(att => kept.has(att.id))
  })

  const existingAsSyntheticSiblings = (): FileAttachment[] =>
    keptExistingAttachments().map(att => ({
      id: att.id,
      file: new File([], att.filename, { type: att.mimeType }),
      filename: att.filename,
      mimeType: att.mimeType,
      data: new Uint8Array(),
      size: Number(att.sizeBytes),
    }))

  const binding = createEditorBinding({
    value: () => props.value,
    onChange: setText,
  })

  const liveMarkdown = () => readEditorMarkdown?.() ?? currentText()

  const isBusy = () => Boolean(props.submitting || localSubmitting())

  const ingestion = createAttachmentIngestion({
    capture: () => ({ key: readKey }),
    owns: () => alive && !props.disabled && !isBusy(),
    attachments: () => currentAttachments(),
    siblingAttachments: () => existingAsSyntheticSiblings(),
    write: next => setAttachments(next),
    capabilities: () => ANY_FILE_ATTACHMENT_CAPABILITIES,
    providerLabel: () => 'This comment',
    textBytes: () => utf8ByteLength(liveMarkdown()),
  })

  const canSubmit = createMemo(() => {
    if (props.disabled || isBusy())
      return false
    return currentText().trim().length > 0
  })

  const handleSubmit = async (overrideMarkdown?: string): Promise<boolean> => {
    if (props.disabled || isBusy())
      return false
    if (hasPendingAttachmentReads(readKey)) {
      showWarnToast(ATTACHMENT_READ_PENDING_WARNING)
      return false
    }
    const body = (overrideMarkdown ?? liveMarkdown()).trim()
    if (!body)
      return false
    setConfirmDiscard(false)
    setLocalSubmitting(true)
    try {
      const result = await props.onSubmit({
        body,
        newAttachments: [...currentAttachments()],
        keepAttachmentIds: [...currentKeptIds()],
      })
      return result !== false
    }
    catch {
      return false
    }
    finally {
      if (alive)
        setLocalSubmitting(false)
    }
  }

  const requestCancel = () => {
    if (isBusy())
      return
    const live = liveMarkdown()
    if (live !== currentText())
      setText(live)
    const baselineText = props.initialMarkdown ?? ''
    const dirtyNow = live !== baselineText
      || currentAttachments().length > 0
      || currentKeptIds().length !== (props.existingAttachments ?? []).length
    if (!dirtyNow) {
      props.onCancel()
      return
    }
    setConfirmDiscard(true)
  }

  const handleKeyDown = (e: KeyboardEvent) => {
    if (e.key !== 'Escape' || e.defaultPrevented || hasOpenMenuPopover())
      return
    e.preventDefault()
    e.stopPropagation()
    if (confirmDiscard()) {
      setConfirmDiscard(false)
      focusEditor?.()
      return
    }
    requestCancel()
  }

  const commentCompletion: CompletionConfig = {
    triggers: ['mention', 'emoji', 'character'],
    getTarget: () => {
      const explicit = props.completionTarget?.()
      const selected = draftComments?.resolvedTargetAgent()
      const resolved = explicit?.workerId && selected?.workerId !== explicit.workerId ? undefined : selected
      return {
        workerId: explicit?.workerId ?? resolved?.workerId,
        agentId: explicit?.agentId ?? resolved?.agentId,
        workingDir: explicit?.workingDir ?? resolved?.workingDir,
        workspaceId: explicit?.workspaceId,
      }
    },
    placement: 'below',
  }

  const handleFileInputChange = (e: Event) => {
    const input = e.currentTarget as HTMLInputElement
    const files = input.files
    if (files && files.length > 0)
      void ingestion.addFiles(files)
    input.value = ''
  }

  const submitLabel = () => props.submitLabel ?? (props.mode === 'edit' ? 'Save' : 'Add Comment')

  return (
    <div
      class={styles.root}
      onKeyDown={handleKeyDown}
      data-testid="draft-comment-editor-form"
      data-inline-comment-overlay=""
      data-selection-skip=""
      data-no-tap-select=""
    >
      <MarkdownEditor
        surface="comment"
        completion={commentCompletion}
        initialMarkdown={initialText}
        minHeight={props.minHeight ?? 72}
        maxHeight={props.maxHeight ?? 260}
        disabled={props.disabled || isBusy()}
        {...(props.autoFocus === false ? { suppressAutoFocus: () => true } : {})}
        ariaLabel={props.ariaLabel ?? (props.mode === 'edit' ? 'Edit draft comment' : 'Write draft comment')}
        onMarkdownChange={binding.onMarkdownChange}
        onDocChange={binding.onDocChange}
        onSend={markdown => handleSubmit(markdown)}
        attachments={{
          onPaste: (files) => {
            void ingestion.addFiles(files, true)
          },
          onDrop: (dataTransfer, shiftKey) => {
            if (!shiftKey)
              void ingestion.addDroppedDataTransfer(dataTransfer)
          },
        }}
        imperative={{
          contentRef: binding.contentRef,
          readRef: (read) => {
            readEditorMarkdown = read
            binding.readRef(read)
          },
          focusRef: (focus) => { focusEditor = focus },
        }}
      />

      <Show when={keptExistingAttachments().length > 0}>
        <div class={styles.existingAttachmentsRow} data-testid="draft-comment-existing-attachments">
          <For each={keptExistingAttachments()}>
            {att => (
              <div class={styles.existingAttachmentChip} data-testid="draft-comment-existing-attachment">
                <Tooltip text={`${att.filename} — Preview Attachment`}>
                  <button
                    type="button"
                    class={styles.existingAttachmentButton}
                    onClick={() => void props.onPreviewExistingAttachment?.(att)}
                    data-testid="draft-comment-existing-attachment-preview"
                  >
                    <span class={styles.attachmentIcon}>
                      <Icon icon={isImageMimeType(att.mimeType) ? FileImageIcon : FileIcon} size="xs" />
                    </span>
                    <span class={clippedText}>{att.filename}</span>
                  </button>
                </Tooltip>
                <Tooltip text="Remove Attachment" ariaLabel>
                  <button
                    type="button"
                    class={styles.removeButton}
                    disabled={props.disabled || isBusy()}
                    onClick={() => setKeptIds(currentKeptIds().filter(id => id !== att.id))}
                    data-testid="draft-comment-existing-attachment-remove"
                  >
                    <Icon icon={X} size="xs" />
                  </button>
                </Tooltip>
              </div>
            )}
          </For>
        </div>
      </Show>

      <AttachmentStrip
        attachments={currentAttachments}
        onRemove={id => setAttachments(currentAttachments().filter(att => att.id !== id))}
      />

      <Show when={props.error}>
        {message => (
          <div class={styles.errorBanner} role="alert" data-testid="draft-comment-error">
            {message()}
          </div>
        )}
      </Show>

      <Show when={confirmDiscard()}>
        <div class={styles.discardBar} role="alertdialog" aria-label="Discard unsaved changes" data-testid="draft-comment-discard-confirm">
          <span>Discard unsaved changes?</span>
          <div class={actionsFooter}>
            <button
              type="button"
              class="outline small"
              onClick={() => {
                setConfirmDiscard(false)
                focusEditor?.()
              }}
              data-testid="draft-comment-keep-editing"
            >
              Keep Editing
            </button>
            <button
              type="button"
              class="small"
              onClick={() => {
                setConfirmDiscard(false)
                props.onCancel()
              }}
              data-testid="draft-comment-discard"
            >
              Discard
            </button>
          </div>
        </div>
      </Show>

      <input
        ref={fileInputRef}
        type="file"
        multiple
        class={styles.hiddenInput}
        onChange={handleFileInputChange}
        data-testid="draft-comment-file-input"
      />

      <div class={styles.footerRow}>
        <Tooltip text="Attach File">
          <button
            type="button"
            class="outline small"
            disabled={props.disabled || isBusy()}
            onClick={() => fileInputRef?.click()}
            data-testid="draft-comment-attach"
          >
            <Icon icon={Paperclip} size="xs" />
            Attach File
          </button>
        </Tooltip>

        <div class={actionsFooter}>
          <button
            type="button"
            class="outline small"
            disabled={isBusy()}
            onClick={requestCancel}
            data-testid="draft-comment-cancel"
          >
            Cancel
          </button>
          <button
            type="button"
            class="small"
            disabled={!canSubmit()}
            onClick={() => void handleSubmit()}
            data-testid="draft-comment-submit"
          >
            {submitLabel()}
          </button>
        </div>
      </div>
    </div>
  )
}
