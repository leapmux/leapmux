import type { EditorState, Transaction } from '@milkdown/prose/state'
import { joinTextblockBackward } from '@milkdown/prose/commands'
import { liftListItem } from '@milkdown/prose/schema-list'

type Dispatch = (tr: Transaction) => void

/** Join the two lists that meet at `pos`, when both are of one kind. They look like one list. */
function joinListsAt(tr: Transaction, pos: number): void {
  const { nodeBefore, nodeAfter } = tr.doc.resolve(pos)
  if (nodeBefore && nodeBefore.type === nodeAfter?.type && nodeBefore.firstChild?.type.name === 'list_item')
    tr.join(pos)
}

/**
 * Take the list item that starts at the caret out of its list by one level. In a nested
 * list, it becomes an item of the outer list. In an outermost list, it becomes a
 * paragraph, and the items after it start a second list.
 */
export function liftListItemAtCaret(state: EditorState, dispatch: Dispatch): boolean {
  const item = state.selection.$from.node(-1)
  return liftListItem(item.type)(state, (tr) => {
    const { $from: $caret } = tr.selection
    if (item.childCount > 1 && $caret.node(-1).type !== item.type) {
      // The other blocks of the item stand before the second list now, and the last of
      // them can be a list.
      let end = $caret.after()
      for (let index = 1; index < item.childCount; index++)
        end += item.child(index).nodeSize
      joinListsAt(tr, end)
    }
    dispatch(tr.scrollIntoView())
  })
}

/**
 * Join the paragraph at the caret to the last text of the list above it. ProseMirror
 * would make the paragraph an item of that list again, so Backspace would go back and
 * forth between the two.
 */
export function joinParagraphToListAbove(state: EditorState, dispatch: Dispatch): boolean {
  const { $from } = state.selection
  const above = state.doc.resolve($from.before()).nodeBefore
  if (above?.firstChild?.type.name !== 'list_item')
    return false
  let last = above
  while (last.lastChild && !last.isTextblock)
    last = last.lastChild
  if (last.type !== $from.parent.type)
    return false
  return joinTextblockBackward(state, (tr) => {
    // Without the paragraph, the list above meets the list that followed it.
    joinListsAt(tr, tr.mapping.map($from.after()))
    dispatch(tr.scrollIntoView())
  })
}
