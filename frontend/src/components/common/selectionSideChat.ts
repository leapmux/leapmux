import type { Accessor } from 'solid-js'
import type { ReviewCommentAnchor } from '~/generated/proto/leapmux/v1/git_pb'
import { createStableContext } from '~/lib/createStableContext'

/** What the user selected, for a question about it. */
export interface SideChatSelection {
  /** Absent when no anchor can describe the selection, as for a selection over two diff hunks. */
  anchor?: ReviewCommentAnchor | undefined
  excerpt: string
  /** Text that the user already typed for this selection. The card opens with it, unsent. */
  question?: string | undefined
  /** The rectangle of everything that the user selected, in the viewport. */
  rect: DOMRect | undefined
  /** An element inside the surface, which tells whether the surface is in an open dialog. */
  element: Element
}

/** Starts a side chat about a selection of one surface. */
export interface SelectionSideChat {
  /** The agent that answers, for the tooltip of the action. */
  agentTitle: () => string | undefined
  /** Why no side chat can start now. It is the tooltip of the disabled action. */
  disabledReason: () => string | undefined
  /** Opens a card, and returns whether it opened. */
  start: (selection: SideChatSelection) => boolean
}

/** Without a value, the selection toolbar has no **Ask in Side Chat…** action. */
export const SelectionSideChatContext = createStableContext<Accessor<SelectionSideChat | undefined>>('common/selectionSideChat')
