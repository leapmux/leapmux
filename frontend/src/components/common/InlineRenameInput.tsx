import type { JSX } from 'solid-js'
import type { InlineRenameSession } from '~/lib/inlineRenameSession'

export interface InlineRenameInputProps<T> {
  session: InlineRenameSession<T>
  item: T
  class?: string | undefined
  testId?: string | undefined
}

/**
 * Shared inline rename text input wired to an `InlineRenameSession`.
 * Used across the desktop tab strip, mobile tab sheet, and sidebar tab tree so
 * keyboard commit/cancel, click/dblclick isolation, focus tracking, and input
 * binding stay identical on every tab surface.
 */
export function InlineRenameInput<T>(props: InlineRenameInputProps<T>): JSX.Element {
  return (
    <input
      class={props.class}
      data-testid={props.testId}
      type="text"
      value={props.session.editingValue()}
      onInput={e => props.session.setEditingValue(e.currentTarget.value)}
      onKeyDown={(e) => {
        e.stopPropagation()
        if (e.key === 'Enter') {
          e.preventDefault()
          props.session.commitEdit(props.item)
        }
        else if (e.key === 'Escape') {
          props.session.cancelEdit()
        }
      }}
      onClick={e => e.stopPropagation()}
      onDblClick={e => e.stopPropagation()}
      onFocus={() => props.session.onInputFocus()}
      ref={el => props.session.bindInput(el)}
    />
  )
}
