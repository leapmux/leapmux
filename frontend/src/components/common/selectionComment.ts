import type { Accessor } from 'solid-js'
import type { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import type { LineRange } from '~/lib/linkFragments'
import { createStableContext } from '~/lib/createStableContext'

export interface FileDiffCommentTarget {
  kind: 'file_diff'
  side: ReviewCommentSide
  oldLines?: LineRange | undefined
  newLines?: LineRange | undefined
  quotedHunk: string
}

export interface FileLinesCommentTarget {
  kind: 'file_lines'
  lines: LineRange
  quotedHunk: string
}

export interface FileQuoteCommentTarget {
  kind: 'file_quote'
  quoteExact: string
  quotePrefix: string
  quoteSuffix: string
  lines?: LineRange | undefined
  quotedHunk: string
}

export interface ArtifactCommentTarget {
  kind: 'artifact'
  artifactId: string
  artifactRevisionId: string
  artifactOrdinal: number
  artifactTitle: string
  elementId?: string | undefined
  elementLabel?: string | undefined
  quoteExact: string
  quotePrefix: string
  quoteSuffix: string
  quotedHunk: string
}

export interface ChatMessageCommentTarget {
  kind: 'chat_message'
  messageSeq: number
  messageId: string
  quoteExact: string
  quotePrefix: string
  quoteSuffix: string
  quotedHunk: string
}

export type SelectionCommentTarget
  = | FileDiffCommentTarget
    | FileLinesCommentTarget
    | FileQuoteCommentTarget
    | ArtifactCommentTarget
    | ChatMessageCommentTarget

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
