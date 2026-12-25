import type { Accessor } from 'solid-js'
import type { LineRange } from '~/lib/linkFragments'
import { createStableContext } from '~/lib/createStableContext'

/** Starts a review comment on the lines that the user selected. */
export interface SelectionComment {
  /** Why no comment can start now. It is the tooltip of the disabled action. */
  disabledReason: () => string | undefined
  /**
   * Start a comment, and return whether it started. `lines` is undefined when the selection has no
   * line numbers of one version, and `beforeChange` says that they count the old version of a diff.
   * It tells the user itself why it refuses a selection.
   */
  start: (lines: LineRange | undefined, beforeChange: boolean) => boolean
}

/** Without a value, the selection toolbar has no **Comment** action. */
export const SelectionCommentContext = createStableContext<Accessor<SelectionComment | undefined>>('common/selectionComment')
