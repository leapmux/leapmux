import type { Accessor, JSX } from 'solid-js'
import type { FileCommentAnchorMeta } from './fileCommentTargets'
import type { FileAttachment } from '~/components/chat/attachments'
import type { SelectionCommentTarget, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { createMemo, Show, useContext } from 'solid-js'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { InlineCommentSlotGroup, InlineNewCommentCard } from '~/components/review/InlineCommentAnnotation'
import { createStableContext } from '~/lib/createStableContext'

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

export type InlineDiffComposerState = InlineComposerState<SelectionCommentTargetOf<'fileDiff'>>
export type InlineLinesComposerState = InlineComposerState<SelectionCommentTargetOf<'fileLines'>>

/** Reactive draft-comment state provided once by `FileViewer` and consumed by leaf views. */
export interface FileViewerComments {
  readonly workerId: Accessor<string | undefined>
  readonly draftComments: Accessor<readonly ReviewDraftComment[]>
  readonly activeDiffBase?: Accessor<string | undefined>
  readonly fileAnchorMeta?: Accessor<FileCommentAnchorMeta>
  readonly activeLinesComposer?: Accessor<InlineLinesComposerState | undefined>
  readonly activeDiffComposer?: Accessor<InlineDiffComposerState | undefined>
  readonly pendingQuoteTarget?: Accessor<SelectionCommentTargetOf<'fileQuote'> | undefined>
  readonly onSaveQuoteComment?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  readonly onCancelQuoteComment?: (() => void) | undefined
  readonly highlightedCommentId?: Accessor<string | undefined>
  readonly onHighlightedCommentHandled?: (() => void) | undefined
  readonly disabled?: Accessor<boolean | undefined>
}

export const FileViewerCommentsContext = createStableContext<FileViewerComments | undefined>('fileviewer/comments')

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
              workerId={opts.workerId()}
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
  contentVersion: Accessor<number>
  contentReady: Accessor<boolean>
}

/** Shared `FloatingCommentOverlay` wrapper for rendered file surfaces (`HtmlFileView`, `MarkdownFileView`). */
export function FileQuoteOverlay(props: FileQuoteOverlayProps): JSX.Element {
  const comments = useContext(FileViewerCommentsContext)
  const quoteDrafts = createMemo(() =>
    (comments?.draftComments() ?? []).filter(c => c.anchor?.target.case === 'fileQuote'),
  )

  return (
    <Show when={quoteDrafts().length > 0 || comments?.pendingQuoteTarget?.() !== undefined}>
      <FloatingCommentOverlay
        container={props.container}
        workerId={() => comments?.workerId() ?? ''}
        comments={quoteDrafts}
        contentVersion={props.contentVersion}
        contentReady={props.contentReady}
        pendingTarget={() => comments?.pendingQuoteTarget?.()}
        onSavePending={comments?.onSaveQuoteComment}
        onCancelPending={comments?.onCancelQuoteComment}
        focusedCommentId={() => comments?.highlightedCommentId?.()}
        onFocusedCommentHandled={comments?.onHighlightedCommentHandled}
        disabled={comments?.disabled?.()}
      />
    </Show>
  )
}
