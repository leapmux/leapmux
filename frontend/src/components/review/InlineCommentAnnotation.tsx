import type { JSX } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewCommentAnchor, ReviewDraftAttachment, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { UnsavedCommentForm } from '~/stores/unsavedComments'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronUp from 'lucide-solid/icons/chevron-up'
import Paperclip from 'lucide-solid/icons/paperclip'
import Pencil from 'lucide-solid/icons/pencil'
import Trash from 'lucide-solid/icons/trash'
import X from 'lucide-solid/icons/x'
import { createEffect, createSignal, For, onCleanup, Show, useContext } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { extractFileAnchor } from '~/lib/draftCommentFileAnchor'
import { formatBytes } from '~/lib/formatBytes'
import { pluralize } from '~/lib/plural'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { useCommentEdit } from './commentEdit'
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

/** Says that the lines above a card changed. The user can focus it, because only its tooltip gives the reason. */
export function AnchorMovedBadge(): JSX.Element {
  return (
    <Tooltip text="These lines no longer hold the text that you selected.">
      <span class="badge compact" data-variant="warning" tabIndex={0} data-testid="anchor-moved">Anchor moved</span>
    </Tooltip>
  )
}

/** The text that a comment is about, for a place that does not show its lines. */
export function CommentQuote(props: { text: string }): JSX.Element {
  return (
    <Show when={props.text}>
      <pre class={styles.quoteExcerpt} data-testid="comment-quote">{props.text}</pre>
    </Show>
  )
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
  const workingDir = t?.case === 'terminal' ? t.value.workingDir : extractFileAnchor({ anchor })?.workingDir
  const agentId = t?.case === 'chatMessage' ? t.value.agentId || undefined : undefined
  return { workerId: workerId || undefined, workingDir: workingDir || undefined, agentId }
}

export interface InlineCommentCardProps {
  workerId: string
  comment: ReviewDraftComment
  highlighted?: boolean | undefined
  /** Whether the lines above the card no longer hold the quote of the comment. */
  anchorMoved?: boolean | undefined
  disabled?: boolean | undefined
  /** When rendered inside a floating popover, replaces the Collapse action with a single Close action. */
  onClose?: (() => void) | undefined
}

export function InlineCommentCard(props: InlineCommentCardProps): JSX.Element {
  const draftComments = useContext(DraftCommentsContext)
  const [collapsed, setCollapsed] = createSignal(false)
  // The card of another comment can take the place of this one, and then the edit changes with it.
  const edit = useCommentEdit(() => props.workerId, () => props.comment)
  const editing = () => edit.editing()
  const busy = () => edit.form().submitting()

  createEffect(() => {
    if (props.highlighted)
      setCollapsed(false)
  })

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
          <Show when={props.anchorMoved}><AnchorMovedBadge /></Show>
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
                edit.start()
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
              onClick={() => void edit.remove()}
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

      {/* An open editor shows the error itself. */}
      <Show when={(!editing() || collapsed()) && edit.form().error()}>
        {msg => <p class={styles.editorError} role="alert">{msg()}</p>}
      </Show>

      <Show when={!collapsed()}>
        <Show when={props.anchorMoved}><CommentQuote text={props.comment.quotedHunk} /></Show>
        <Show
          when={editing() && edit.form()}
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
              comment={unsaved}
              initialMarkdown={props.comment.body}
              existingAttachments={props.comment.attachments}
              autoFocus={edit.takesFocus()}
              completionTarget={() => commentCompletionTarget(props.workerId, props.comment.anchor)}
              onPreviewExistingAttachment={att => previewDraftAttachment(draftComments, props.workerId, props.comment.id, att)}
              onCancel={unsaved.close}
              onSubmit={edit.save}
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
  /** Whether the lines above the editor no longer hold the quote of the target. */
  anchorMoved?: boolean | undefined
  comment: UnsavedCommentForm
  onSave: (body: string, attachments: readonly FileAttachment[]) => Promise<unknown>
}

export function InlineNewCommentCard(props: InlineNewCommentCardProps): JSX.Element {
  return (
    <div class={styles.commentCard} data-testid="inline-comment-composer" data-new-comment="">
      <div class={styles.cardHeader}>
        <div class={styles.headerMeta}>
          <span class="badge compact" data-variant="secondary" data-testid="inline-comment-composer-range">
            {formatTargetRangeLabel(props.target)}
          </span>
          <Show when={props.anchorMoved}><AnchorMovedBadge /></Show>
        </div>
      </div>
      <Show when={props.anchorMoved}><CommentQuote text={props.target.quotedHunk} /></Show>
      <DraftCommentEditor
        mode="create"
        comment={props.comment}
        completionTarget={() => commentCompletionTarget(props.workerId, props.target.anchor)}
        onSubmit={({ body, newAttachments }) => props.onSave(body, newAttachments)}
        onCancel={() => props.comment.close()}
      />
    </div>
  )
}

export interface InlineCommentSlotGroupProps {
  workerId: string
  comments: readonly ReviewDraftComment[]
  highlightedCommentId?: string | undefined
  /** Whether the lines above the card of a comment no longer hold its quote. */
  isMoved?: ((commentId: string) => boolean) | undefined
  disabled?: boolean | undefined
  /** The cards below the comments. */
  children?: JSX.Element | undefined
}

/** The cards at one line of a file. */
export function InlineCommentSlotGroup(props: InlineCommentSlotGroupProps): JSX.Element {
  return (
    <div class={styles.slotGroup} data-testid="inline-comment-slot-group">
      <For each={props.comments}>
        {comment => (
          <InlineCommentCard
            workerId={props.workerId}
            comment={comment}
            highlighted={props.highlightedCommentId === comment.id}
            anchorMoved={props.isMoved?.(comment.id)}
            disabled={props.disabled}
          />
        )}
      </For>
      {props.children}
    </div>
  )
}
