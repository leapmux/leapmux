import type { JSX } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftAttachment, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import Paperclip from 'lucide-solid/icons/paperclip'
import Pencil from 'lucide-solid/icons/pencil'
import Trash from 'lucide-solid/icons/trash'
import { createEffect, createSignal, For, onCleanup, Show, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatBytes } from '~/lib/formatBytes'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { DraftCommentEditor } from './DraftCommentEditor'
import * as styles from './InlineCommentAnnotation.css'

function formatLineSpan(start: number, end: number): string {
  return end > start ? `${start}–${end}` : `${start}`
}

/** Human-readable compact location badge for a persisted draft comment. */
export function formatCommentRangeLabel(comment: ReviewDraftComment): string {
  const target = comment.anchor?.target
  if (!target)
    return 'Comment'
  switch (target.case) {
    case 'fileDiff': {
      const a = target.value
      if (a.side === ReviewCommentSide.OLD)
        return `Old ${formatLineSpan(a.oldStartLine, a.oldEndLine)}`
      if (a.side === ReviewCommentSide.BOTH)
        return `Old ${formatLineSpan(a.oldStartLine, a.oldEndLine)} · New ${formatLineSpan(a.newStartLine, a.newEndLine)}`
      return `New ${formatLineSpan(a.newStartLine, a.newEndLine)}`
    }
    case 'fileLines': {
      const a = target.value
      return a.endLine > a.startLine ? `Lines ${a.startLine}–${a.endLine}` : `Line ${a.startLine}`
    }
    case 'fileQuote': {
      const a = target.value
      if (a.startLine >= 1)
        return a.endLine > a.startLine ? `Quote · Lines ${a.startLine}–${a.endLine}` : `Quote · Line ${a.startLine}`
      return 'Quote'
    }
    case 'artifact': {
      const a = target.value
      const ver = `v${a.artifactOrdinal.toString()}`
      return a.elementLabel ? `${ver} · ${a.elementLabel}` : ver
    }
    case 'chatMessage':
      return `Message #${target.value.messageSeq.toString()}`
    default:
      return 'Comment'
  }
}

/** Human-readable compact location badge for a new-comment selection target. */
export function formatTargetRangeLabel(target: SelectionCommentTarget): string {
  switch (target.kind) {
    case 'file_diff': {
      if (target.side === ReviewCommentSide.OLD && target.oldLines)
        return `Old ${formatLineSpan(target.oldLines.startLine, target.oldLines.endLine)}`
      if (target.side === ReviewCommentSide.BOTH && target.oldLines && target.newLines)
        return `Old ${formatLineSpan(target.oldLines.startLine, target.oldLines.endLine)} · New ${formatLineSpan(target.newLines.startLine, target.newLines.endLine)}`
      if (target.newLines)
        return `New ${formatLineSpan(target.newLines.startLine, target.newLines.endLine)}`
      return 'Diff comment'
    }
    case 'file_lines':
      return target.lines.endLine > target.lines.startLine
        ? `Lines ${target.lines.startLine}–${target.lines.endLine}`
        : `Line ${target.lines.startLine}`
    case 'file_quote':
      if (target.lines) {
        return target.lines.endLine > target.lines.startLine
          ? `Quote · Lines ${target.lines.startLine}–${target.lines.endLine}`
          : `Quote · Line ${target.lines.startLine}`
      }
      return 'Quote'
    case 'artifact': {
      const ver = `v${target.artifactOrdinal}`
      return target.elementLabel ? `${ver} · ${target.elementLabel}` : ver
    }
    case 'chat_message':
      return `Message #${target.messageSeq}`
  }
}

export function triggerAttachmentDownload(att: ReviewDraftAttachment): void {
  const bytes = Uint8Array.from(att.data)
  const blob = new Blob([bytes], { type: att.mimeType || 'application/octet-stream' })
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = att.filename || 'attachment'
  document.body.appendChild(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function InlineCommentAttachments(props: {
  workerId: string
  commentId: string
  attachments: readonly ReviewDraftAttachment[]
}): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const [preview, setPreview] = createSignal<{ id: string, filename: string, url: string } | undefined>(undefined)
  const [loadingId, setLoadingId] = createSignal<string | undefined>(undefined)

  const clearPreview = () => {
    const current = preview()
    if (current)
      URL.revokeObjectURL(current.url)
    setPreview(undefined)
  }

  onCleanup(clearPreview)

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
        triggerAttachmentDownload(full)
      }
    }
    catch {
      showWarnToast('Failed to load attachment.')
    }
    finally {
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
              <span class={styles.attachmentChipName}>{att.filename}</span>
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

export interface InlineCommentCardProps {
  workerId: string
  comment: ReviewDraftComment
  highlighted?: boolean | undefined
  disabled?: boolean | undefined
}

export function InlineCommentCard(props: InlineCommentCardProps): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const [collapsed, setCollapsed] = createSignal(false)
  const [editing, setEditing] = createSignal(false)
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

  const handlePreviewExisting = async (att: ReviewDraftAttachment) => {
    if (!draftComments)
      return
    const full = await draftComments.getAttachment(props.workerId, props.comment.id, att.id)
    if (full)
      triggerAttachmentDownload(full)
  }

  const handleEditSubmit = async (result: { body: string, newAttachments: FileAttachment[], keepAttachmentIds: string[] }) => {
    if (!draftComments)
      return
    setBusy(true)
    setErrorText(undefined)
    try {
      await draftComments.updateComment(props.workerId, {
        comment: {
          id: props.comment.id,
          workspaceId: props.comment.workspaceId,
          repoRoot: props.comment.repoRoot,
          branchName: props.comment.branchName,
          anchor: props.comment.anchor,
          quotedHunk: props.comment.quotedHunk,
          body: result.body,
          attachments: toReviewDraftAttachments(result.newAttachments),
        },
        keepAttachmentIds: result.keepAttachmentIds,
      })
      setEditing(false)
    }
    catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Failed to save comment.')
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
          <span class={styles.rangeBadge} data-testid="inline-comment-range">
            {formatCommentRangeLabel(props.comment)}
          </span>
          <Show when={collapsed()}>
            <span class={styles.collapsedPreview}>
              {props.comment.body.replace(/\s+/g, ' ').trim()}
            </span>
          </Show>
        </div>
        <div class={styles.cardActions}>
          <IconButton
            icon={collapsed() ? ChevronDown : ChevronUp}
            size="sm"
            title={collapsed() ? 'Expand Comment' : 'Collapse Comment'}
            aria-label={collapsed() ? 'Expand Comment' : 'Collapse Comment'}
            data-testid="inline-comment-toggle-collapse"
            onClick={() => setCollapsed(c => !c)}
          />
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
                setEditing(true)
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
        </div>
      </div>

      <Show when={errorText()}>
        {msg => <p class={styles.editorError} role="alert">{msg()}</p>}
      </Show>

      <Show when={!collapsed()}>
        <Show
          when={editing()}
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
          <DraftCommentEditor
            mode="edit"
            initialMarkdown={props.comment.body}
            existingAttachments={props.comment.attachments}
            submitting={busy()}
            onPreviewExistingAttachment={att => void handlePreviewExisting(att)}
            onCancel={() => {
              setEditing(false)
              setErrorText(undefined)
            }}
            onSubmit={result => void handleEditSubmit(result)}
          />
        </Show>
      </Show>
    </article>
  )
}

export interface InlineNewCommentCardProps {
  target: SelectionCommentTarget
  value: string
  onChange: (value: string) => void
  attachments: FileAttachment[]
  onAttachmentsChange: (attachments: FileAttachment[]) => void
  submitting?: boolean | undefined
  error?: string | undefined
  onSubmit: (body: string, attachments: readonly FileAttachment[]) => void | Promise<void>
  onCancel: () => void
}

export function InlineNewCommentCard(props: InlineNewCommentCardProps): JSX.Element {
  return (
    <div class={styles.commentCard} data-testid="inline-comment-composer">
      <div class={styles.cardHeader}>
        <div class={styles.headerMeta}>
          <span class={styles.rangeBadge} data-testid="inline-comment-composer-range">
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
      <Show when={props.composer}>
        {props.composer}
      </Show>
    </div>
  )
}
