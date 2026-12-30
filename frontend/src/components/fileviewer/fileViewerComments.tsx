import type { Accessor, JSX } from 'solid-js'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { createMemo, Show } from 'solid-js'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { InlineCommentSlotGroup, InlineNewCommentCard } from '~/components/review/InlineCommentAnnotation'

/**
 * Stable inline composer descriptor shared by `TextFileView` and `VersionDiffView`.
 *
 * `target` identifies the active anchor slot; mutable form state is exposed as reactive
 * accessors so typing or attaching files never reallocates the composer object or
 * retriggers slot/gutter memos.
 */
export interface InlineComposerState<T extends SelectionCommentTarget = SelectionCommentTarget> {
  readonly target: T
  readonly value: Accessor<string>
  readonly onChange: (value: string) => void
  readonly attachments: Accessor<FileAttachment[]>
  readonly onAttachmentsChange: (attachments: FileAttachment[]) => void
  readonly submitting: Accessor<boolean>
  readonly error: Accessor<string | undefined>
  readonly onSubmit: (body: string, attachments: readonly FileAttachment[]) => boolean | void | Promise<boolean | void>
  readonly onCancel: () => void
}

export type InlineDiffComposerState = InlineComposerState<Extract<SelectionCommentTarget, { kind: 'file_diff' }>>
export type InlineLinesComposerState = InlineComposerState<Extract<SelectionCommentTarget, { kind: 'file_lines' }>>

/** Renders one Pierre inline annotation slot containing saved comments and an optional new-comment composer. */
export function renderInlineAnnotationSlot<T extends SelectionCommentTarget>(opts: {
  slotName: string
  workerId: Accessor<string | undefined>
  comments: Accessor<readonly ReviewDraftComment[]>
  highlightedCommentId: Accessor<string | undefined>
  disabled: Accessor<boolean | undefined>
  activeComposer: Accessor<InlineComposerState<T> | undefined>
  composerSlot: Accessor<string | undefined>
}): JSX.Element {
  return (
    <InlineCommentSlotGroup
      workerId={opts.workerId() ?? ''}
      comments={opts.comments()}
      highlightedCommentId={opts.highlightedCommentId()}
      disabled={opts.disabled()}
      composer={(
        <Show when={opts.composerSlot() === opts.slotName ? opts.activeComposer() : undefined}>
          {active => (
            <InlineNewCommentCard
              target={active().target}
              value={active().value()}
              onChange={active().onChange}
              attachments={active().attachments()}
              onAttachmentsChange={active().onAttachmentsChange}
              submitting={active().submitting()}
              error={active().error()}
              onSubmit={active().onSubmit}
              onCancel={active().onCancel}
            />
          )}
        </Show>
      )}
    />
  )
}

export interface FileQuoteOverlayProps {
  container: Accessor<HTMLElement | undefined>
  workerId?: string | undefined
  draftComments?: readonly ReviewDraftComment[] | undefined
  contentVersion: Accessor<number>
  contentReady: Accessor<boolean>
  pendingQuoteTarget?: Extract<SelectionCommentTarget, { kind: 'file_quote' }> | undefined
  onSaveQuoteComment?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  onCancelQuoteComment?: (() => void) | undefined
  highlightedCommentId?: string | undefined
  onHighlightedCommentHandled?: (() => void) | undefined
  commentsDisabled?: boolean | undefined
}

/** Shared `FloatingCommentOverlay` wrapper for rendered file surfaces (`HtmlFileView`, `MarkdownFileView`). */
export function FileQuoteOverlay(props: FileQuoteOverlayProps): JSX.Element {
  const quoteDrafts = createMemo(() =>
    (props.draftComments ?? []).filter(c => c.anchor?.target.case === 'fileQuote'),
  )

  return (
    <Show when={quoteDrafts().length > 0 || props.pendingQuoteTarget !== undefined}>
      <FloatingCommentOverlay
        container={props.container}
        workerId={() => props.workerId ?? ''}
        comments={quoteDrafts}
        contentVersion={props.contentVersion}
        contentReady={props.contentReady}
        pendingTarget={() => props.pendingQuoteTarget}
        onSavePending={props.onSaveQuoteComment}
        onCancelPending={props.onCancelQuoteComment}
        focusedCommentId={() => props.highlightedCommentId}
        onFocusedCommentHandled={props.onHighlightedCommentHandled}
        disabled={props.commentsDisabled}
      />
    </Show>
  )
}
