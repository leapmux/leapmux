import type { Component } from 'solid-js'
import { createRenderEffect } from 'solid-js'

export interface TriStateCheckboxProps {
  /** Whether every row is checked, only some of them, or none. */
  'state': 'all' | 'some' | 'none'
  /** A click checks every row, and unchecks them when each one is checked. */
  'onChange': (checked: boolean) => void
  'disabled'?: boolean | undefined
  'aria-label': string
}

/** The checkbox of a group of rows. */
export const TriStateCheckbox: Component<TriStateCheckboxProps> = props => (
  <input
    type="checkbox"
    aria-label={props['aria-label']}
    checked={props.state === 'all'}
    ref={el => createRenderEffect(() => {
      el.indeterminate = props.state === 'some'
    })}
    disabled={props.disabled}
    onChange={(e) => {
      // The browser changed the box already, and the rows decide what it shows.
      e.currentTarget.checked = props.state === 'all'
      e.currentTarget.indeterminate = props.state === 'some'
      props.onChange(props.state !== 'all')
    }}
  />
)
