import type { Component, JSX } from 'solid-js'
import type { AttentionRow } from './attentionRow'

/**
 * One entry of a menu in the queue. The menu follows its button, so it moves when the entries of the queue move. A click at that
 * moment can hit another choice, so it does nothing, and the menu stays open for the next click.
 */
export const AttentionChoice: Component<{
  'row': AttentionRow
  'onChoose': (button: HTMLButtonElement) => void
  'children': JSX.Element
  'aria-label'?: string | undefined
  'aria-description'?: string | undefined
}> = props => (
  <button
    type="button"
    role="menuitem"
    aria-label={props['aria-label']}
    aria-description={props['aria-description']}
    aria-disabled={props.row.settling() || undefined}
    onClick={(event) => {
      if (props.row.settling())
        event.stopPropagation()
      else
        props.onChoose(event.currentTarget)
    }}
  >
    {props.children}
  </button>
)
