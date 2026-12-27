import type { JSX } from 'solid-js'
import type { InlineRenameSession } from '~/lib/inlineRenameSession'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'

export interface InlineRenameInputProps<T> {
  session: InlineRenameSession<T>
  item: T
  class?: string | undefined
  testId?: string | undefined
  ariaLabel?: string | undefined
  maxLength?: number | undefined
}

/**
 * Shared inline rename text input wired to an `InlineRenameSession`.
 * Used across the desktop tab strip, mobile tab sheet, and sidebar row lists
 * (tabs, workspaces, workers) so keyboard commit/cancel, IME handling,
 * click/dblclick isolation, focus tracking, and input binding stay identical.
 */
export function InlineRenameInput<T>(props: InlineRenameInputProps<T>): JSX.Element {
  return (
    <input
      class={props.class}
      data-testid={props.testId}
      aria-label={props.ariaLabel}
      maxLength={props.maxLength}
      type="text"
      value={props.session.editingValue()}
      onInput={e => props.session.setEditingValue(e.currentTarget.value)}
      onKeyDown={(e) => {
        e.stopPropagation()
        if (isImeKeyEvent(e))
          return
        if (e.key === 'Enter') {
          e.preventDefault()
          props.session.commitEdit(props.item)
        }
        else if (e.key === 'Escape') {
          e.preventDefault()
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
