import type { JSX } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewCommentAnchor, ReviewDraftAttachment, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import Paperclip from 'lucide-solid/icons/paperclip'
import Pencil from 'lucide-solid/icons/pencil'
import Trash from 'lucide-solid/icons/trash'
import X from 'lucide-solid/icons/x'
import { batch, createEffect, createSignal, For, onCleanup, Show, useContext } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatBytes } from '~/lib/formatBytes'
import { pluralize } from '~/lib/plural'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { useUnsavedComment } from '~/stores/unsavedComments'
import { downloadDraftAttachment, previewDraftAttachment } from './draftCommentActions'
import { DraftCommentEditor } from './DraftCommentEditor'
import * as styles from './InlineCommentAnnotation.css'

interface LineSpan {
  startLine: number
  endLine: number
}

function formatLineSpan(start: number, end: number): string {
  return end > start ? `${start}–${end}` : `${start}`
}

function formatFileDiffLabel(
  side: ReviewCommentSide,
  oldSpan: LineSpan | undefined,
  newSpan: LineSpan | undefined,
): string {
  if (side === ReviewCommentSide.OLD && oldSpan)
    return `Old ${formatLineSpan(oldSpan.startLine, oldSpan.endLine)}`
  if (side === ReviewCommentSide.BOTH && oldSpan && newSpan)
    return `Old ${formatLineSpan(oldSpan.startLine, oldSpan.endLine)} · New ${formatLineSpan(newSpan.startLine, newSpan.endLine)}`
  if (newSpan)
    return `New ${formatLineSpan(newSpan.startLine, newSpan.endLine)}`
  return 'Diff comment'
}

function formatFileLinesLabel(start: number, end: number): string {
  return end > start ? `Lines ${start}–${end}` : `Line ${start}`
}

function formatFileQuoteLabel(span: LineSpan | undefined): string {
  if (span && span.startLine >= 1)
    return `Quote · ${formatFileLinesLabel(span.startLine, span.endLine)}`
  return 'Quote'
}

function formatArtifactLabel(ordinal: number | bigint, elementLabel?: string): string {
  const ver = `v${ordinal.toString()}`
  return elementLabel ? `${ver} · ${elementLabel}` : ver
}

function formatChatMessageLabel(messageSeq: number | bigint): string {
  return `Message #${messageSeq.toString()}`
}

/** Human-readable compact location badge for a proto `ReviewCommentAnchor`. */
export function formatAnchorRangeLabel(anchor: ReviewCommentAnchor | undefined): string {
  const target = anchor?.target
  if (!target)
    return 'Comment'
  switch (target.case) {
    case 'fileDiff': {
      const a = target.value
      return formatFileDiffLabel(
        a.side,
        a.oldStartLine >= 1 ? { startLine: a.oldStartLine, endLine: a.oldEndLine } : undefined,
        a.newStartLine >= 1 ? { startLine: a.newStartLine, endLine: a.newEndLine } : undefined,
      )
    }
    case 'fileLines':
      return formatFileLinesLabel(target.value.startLine, target.value.endLine)
    case 'fileQuote':
      return formatFileQuoteLabel(target.value.startLine >= 1 ? { startLine: target.value.startLine, endLine: target.value.endLine } : undefined)
    case 'artifact':
      return formatArtifactLabel(target.value.artifactOrdinal, target.value.elementLabel)
    case 'chatMessage':
      return formatChatMessageLabel(target.value.messageSeq)
    case 'terminal':
      return pluralize(target.value.lineCount, 'line')
    default:
      return 'Comment'
  }
}

/** Human-readable compact location badge for a persisted draft comment. */
export function formatCommentRangeLabel(comment: ReviewDraftComment): string {
  return formatAnchorRangeLabel(comment.anchor)
}

/** Human-readable compact location badge for a new-comment selection target. */
export function formatTargetRangeLabel(target: SelectionCommentTarget): string {
  const { case: kind, value } = target.anchor.target
  // A terminal has no heading of its own around the editor, as a file or a transcript has.
  if (kind === 'terminal')
    return `Terminal ${value.terminalTitle}, ${formatAnchorRangeLabel(target.anchor)}`
  return formatAnchorRangeLabel(target.anchor)
}

export function InlineCommentAttachments(props: {
  workerId: string
  commentId: string
  attachments: readonly ReviewDraftAttachment[]
}): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const [preview, setPreview] = createSignal<{ id: string, filename: string, url: string } | undefined>(undefined)
  const [loadingId, setLoadingId] = createSignal<string | undefined>(undefined)
  let alive = true

  const clearPreview = () => {
    const current = preview()
    if (current)
      URL.revokeObjectURL(current.url)
    setPreview(undefined)
  }

  onCleanup(() => {
    alive = false
    clearPreview()
  })

  const handleOpenAttachment = async (att: ReviewDraftAttachment) => {
    if (!draftComments)
      return
    if (preview()?.id === att.id) {
      clearPreview()
      return
    }
    setLoadingId(att.id)
    try {
      const full = await draftComments.getAttachment(props.workerId, props.commentId, att.id)
      if (!alive)
        return
      if (!full) {
        showWarnToast('Attachment could not be loaded.')
        return
      }
      if (full.mimeType.startsWith('image/')) {
        clearPreview()
        const blob = new Blob([Uint8Array.from(full.data)], { type: full.mimeType })
        const url = URL.createObjectURL(blob)
        setPreview({ id: att.id, filename: full.filename, url })
      }
      else {
        await downloadDraftAttachment(full)
      }
    }
    catch {
      if (alive)
        showWarnToast('Failed to load attachment.')
    }
    finally {
      if (alive)
        setLoadingId(undefined)
    }
  }

  return (
    <Show when={props.attachments.length > 0}>
      <div class={styles.attachmentRow} data-testid="comment-attachments-row">
        <For each={props.attachments}>
          {att => (
            <button
              type="button"
              class={styles.attachmentChip}
              data-testid={`comment-attachment-chip-${att.id}`}
              disabled={loadingId() === att.id}
              onClick={() => void handleOpenAttachment(att)}
            >
              <Icon icon={Paperclip} size="xs" />
              <ClippedText text={att.filename} class={styles.attachmentChipName} />
              <span class={styles.attachmentChipSize}>{formatBytes(Number(att.sizeBytes))}</span>
            </button>
          )}
        </For>
      </div>
      <Show when={preview()}>
        {item => (
          <div class={styles.previewImageBox} data-testid="comment-attachment-preview">
            <img class={styles.previewImage} src={item().url} alt={item().filename} />
          </div>
        )}
      </Show>
    </Show>
  )
}

export function commentCompletionTarget(workerId: string | undefined, anchor: ReviewCommentAnchor | undefined) {
  const t = anchor?.target
  const workingDir = t?.case === 'fileDiff' || t?.case === 'fileLines' || t?.case === 'fileQuote'
    ? t.value.workingDir || undefined
    : undefined
  const agentId = t?.case === 'chatMessage' ? t.value.agentId || undefined : undefined
  return { workerId: workerId || undefined, workingDir, agentId }
}

export interface InlineCommentCardProps {
  workerId: string
  comment: ReviewDraftComment
  highlighted?: boolean | undefined
  disabled?: boolean | undefined
  /** When rendered inside a floating popover, replaces the Collapse action with a single Close action. */
  onClose?: (() => void) | undefined
}

export function InlineCommentCard(props: InlineCommentCardProps): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const [collapsed, setCollapsed] = createSignal(false)
  // The card of another comment can take the place of this one, and then the edit changes with it.
  const edit = useUnsavedComment<true>(draftComments?.unsavedComments, () => `edit:${props.workerId}:${props.comment.id}`)
  const editing = () => edit().target() !== undefined
  const startEdit = () => batch(() => {
    edit().setBody(props.comment.body)
    edit().setKeptAttachmentIds(props.comment.attachments.map(({ id }) => id))
    edit().setTarget(true)
  })
  const [busy, setBusy] = createSignal(false)
  const [errorText, setErrorText] = createSignal<string | undefined>(undefined)

  createEffect(() => {
    if (props.highlighted)
      setCollapsed(false)
  })

  const handleDelete = async () => {
    if (!draftComments || busy())
      return
    setBusy(true)
    setErrorText(undefined)
    try {
      await draftComments.deleteComment(props.workerId, props.comment.id)
    }
    catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Failed to delete comment.')
    }
    finally {
      setBusy(false)
    }
  }

  const handlePreviewExisting = (att: ReviewDraftAttachment) =>
    previewDraftAttachment(draftComments, props.workerId, props.comment.id, att)

  const handleEditSubmit = async (result: { body: string, newAttachments: FileAttachment[], keepAttachmentIds: string[] }): Promise<boolean> => {
    if (!draftComments)
      return false
    const saved = edit()
    setBusy(true)
    setErrorText(undefined)
    try {
      await draftComments.editComment(props.workerId, props.comment, result)
      saved.close()
      return true
    }
    catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Failed to save comment.')
      return false
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <article
      class={styles.commentCard}
      classList={{ [styles.commentCardHighlighted]: props.highlighted === true }}
      data-testid="inline-comment-card"
      data-comment-id={props.comment.id}
    >
      <div class={styles.cardHeader}>
        <div class={styles.headerMeta}>
          <span class="badge compact" data-variant="secondary" data-testid="inline-comment-range">
            {formatCommentRangeLabel(props.comment)}
          </span>
          <Show when={collapsed()}>
            <span class={styles.collapsedPreview}>
              {props.comment.body.replace(/\s+/g, ' ').trim()}
            </span>
          </Show>
        </div>
        <div class={styles.cardActions}>
          <Show when={!props.onClose}>
            <IconButton
              icon={collapsed() ? ChevronDown : ChevronUp}
              size="sm"
              title={collapsed() ? 'Expand Comment' : 'Collapse Comment'}
              aria-label={collapsed() ? 'Expand Comment' : 'Collapse Comment'}
              data-testid="inline-comment-toggle-collapse"
              onClick={() => setCollapsed(c => !c)}
            />
          </Show>
          <Show when={!props.disabled && !editing()}>
            <IconButton
              icon={Pencil}
              size="sm"
              title="Edit Comment"
              aria-label="Edit Comment"
              data-testid="inline-comment-edit"
              state={busy() ? IconButtonState.Disabled : IconButtonState.Enabled}
              onClick={() => {
                setCollapsed(false)
                startEdit()
              }}
            />
          </Show>
          <Show when={!props.disabled}>
            <IconButton
              icon={Trash}
              size="sm"
              title="Delete Comment"
              aria-label="Delete Comment"
              data-testid="inline-comment-delete"
              state={busy() ? IconButtonState.Disabled : IconButtonState.Enabled}
              onClick={() => void handleDelete()}
            />
          </Show>
          <Show when={props.onClose}>
            {close => (
              <IconButton
                icon={X}
                size="sm"
                title="Close Comment"
                aria-label="Close Comment"
                data-testid="floating-comment-close"
                onClick={() => close()()}
              />
            )}
          </Show>
        </div>
      </div>

      <Show when={errorText()}>
        {msg => <p class={styles.editorError} role="alert">{msg()}</p>}
      </Show>

      <Show when={!collapsed()}>
        <Show
          when={editing() && edit()}
          keyed
          fallback={(
            <>
              <div class={styles.cardBody} data-testid="inline-comment-body">
                <MarkdownText text={props.comment.body} />
              </div>
              <InlineCommentAttachments
                workerId={props.workerId}
                commentId={props.comment.id}
                attachments={props.comment.attachments}
              />
            </>
          )}
        >
          {unsaved => (
            <DraftCommentEditor
              mode="edit"
              initialMarkdown={props.comment.body}
              value={unsaved.body()}
              onValueChange={unsaved.setBody}
              attachments={unsaved.attachments()}
              onAttachmentsChange={unsaved.setAttachments}
              keptAttachmentIds={unsaved.keptAttachmentIds()}
              onKeptAttachmentIdsChange={unsaved.setKeptAttachmentIds}
              existingAttachments={props.comment.attachments}
              submitting={busy()}
              completionTarget={() => commentCompletionTarget(props.workerId, props.comment.anchor)}
              onPreviewExistingAttachment={att => handlePreviewExisting(att)}
              onCancel={() => {
                unsaved.close()
                setErrorText(undefined)
              }}
              onSubmit={result => handleEditSubmit(result)}
            />
          )}
        </Show>
      </Show>
    </article>
  )
}

export interface InlineNewCommentCardProps {
  workerId: string | undefined
  target: SelectionCommentTarget
  value: string
  onChange: (value: string) => void
  attachments: FileAttachment[]
  onAttachmentsChange: (attachments: FileAttachment[]) => void
  submitting?: boolean | undefined
  error?: string | undefined
  onSubmit: (body: string, attachments: readonly FileAttachment[]) => boolean | void | Promise<boolean | void>
  onCancel: () => void
}

export function InlineNewCommentCard(props: InlineNewCommentCardProps): JSX.Element {
  return (
    <div class={styles.commentCard} data-testid="inline-comment-composer">
      <div class={styles.cardHeader}>
        <div class={styles.headerMeta}>
          <span class="badge compact" data-variant="secondary" data-testid="inline-comment-composer-range">
            {formatTargetRangeLabel(props.target)}
          </span>
        </div>
      </div>
      <Show when={props.error}>
        {msg => <p class={styles.editorError} role="alert">{msg()}</p>}
      </Show>
      <DraftCommentEditor
        mode="create"
        value={props.value}
        onValueChange={props.onChange}
        attachments={props.attachments}
        onAttachmentsChange={props.onAttachmentsChange}
        submitting={props.submitting}
        completionTarget={() => commentCompletionTarget(props.workerId, props.target.anchor)}
        onSubmit={result => props.onSubmit(result.body, result.newAttachments)}
        onCancel={props.onCancel}
      />
    </div>
  )
}

export interface InlineCommentSlotGroupProps {
  workerId: string
  comments: readonly ReviewDraftComment[]
  highlightedCommentId?: string | undefined
  disabled?: boolean | undefined
  composer?: JSX.Element | undefined
}

export function InlineCommentSlotGroup(props: InlineCommentSlotGroupProps): JSX.Element {
  return (
    <div class={styles.slotGroup} data-testid="inline-comment-slot-group">
      <For each={props.comments}>
        {comment => (
          <InlineCommentCard
            workerId={props.workerId}
            comment={comment}
            highlighted={props.highlightedCommentId === comment.id}
            disabled={props.disabled}
          />
        )}
      </For>
      {props.composer}
    </div>
  )
}
