import type { Accessor, JSX } from 'solid-js'
import type { SelectionComment } from './selectionComment'
import type { SelectionSideChat } from './selectionSideChat'
import { SelectionCommentContext } from './selectionComment'
import { SelectionSideChatContext } from './selectionSideChat'

/** What a surface adds to the toolbar of its selections, beside the actions that every surface has. */
export function SelectionActionsProvider(props: {
  comment: Accessor<SelectionComment | undefined>
  sideChat: Accessor<SelectionSideChat | undefined>
  children: JSX.Element
}): JSX.Element {
  return (
    // oxlint-disable-next-line solid/reactivity -- the accessors stay the same for the life of the surface
    <SelectionCommentContext.Provider value={props.comment}>
      {/* oxlint-disable-next-line solid/reactivity -- as above */}
      <SelectionSideChatContext.Provider value={props.sideChat}>
        {props.children}
      </SelectionSideChatContext.Provider>
    </SelectionCommentContext.Provider>
  )
}
