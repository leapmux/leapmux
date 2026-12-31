import type { Accessor } from 'solid-js'
import type { SelectedLineExcerpt } from './SelectionQuotePopover'
import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import type { ArtifactQuoteContext, SelectionPart } from '~/lib/quoteUtils'
import { createStableContext } from '~/lib/createStableContext'

export type ResolvedArtifactQuoteContext = ArtifactQuoteContext & {
  isCurrent: () => boolean
  scope?: Element | undefined
}

/** Input passed from `SelectionQuotePopover` to a surface-owned `resolveCommentTarget` callback. */
export type SelectionCommentInput
  = | { kind: 'lines', lineExcerpt: SelectedLineExcerpt }
    | { kind: 'element', excerpt: string, quoteContext?: ResolvedArtifactQuoteContext | undefined }
    | {
      kind: 'text'
      ranges: readonly Range[]
      excerpt: readonly SelectionPart[]
      quoteContext?: ResolvedArtifactQuoteContext | undefined
      container: Element
    }

export type ReviewCommentAnchorCase = NonNullable<ReviewCommentAnchor['target']['case']>

/** Canonical selection comment payload backed directly by proto `ReviewCommentAnchor`. */
export interface SelectionCommentTarget {
  readonly anchor: ReviewCommentAnchor
  readonly quotedHunk: string
}

export interface SelectionCommentTargetOf<K extends ReviewCommentAnchorCase> {
  readonly anchor: ReviewCommentAnchor & { target: Extract<ReviewCommentAnchor['target'], { case: K }> }
  readonly quotedHunk: string
}

/** Starts a draft comment on the selected lines, prose quote, artifact, or chat message. */
export interface SelectionComment {
  /** Why no comment can start now. It is the tooltip of the disabled action. */
  disabledReason: () => string | undefined
  /**
   * Start a comment on the structured target, returning whether a comment editor opened.
   * The host handles notifying the user if the target cannot be commented on.
   */
  start: (target: SelectionCommentTarget) => boolean
}

/** Without a value, the selection toolbar has no **Comment** action. */
export const SelectionCommentContext = createStableContext<Accessor<SelectionComment | undefined>>('common/selectionComment')
