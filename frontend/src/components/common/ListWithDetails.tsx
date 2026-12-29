import type { Component, JSX } from 'solid-js'
import * as styles from './ListWithDetails.css'

export interface ListWithDetailsProps {
  /** The list. Below `sm`, the caller gives a menu in its place, because a phone has no room for both columns. */
  list: JSX.Element
  /** The details of the selected row. */
  children: JSX.Element
}

/**
 * A list at the left, and the details of the selected row at the right, for a `huge` dialog. Each column
 * scrolls alone. Below `sm`, the list stands above the details.
 */
export const ListWithDetails: Component<ListWithDetailsProps> = props => (
  <div class={styles.layout}>
    <div class={styles.listColumn}>{props.list}</div>
    <div class={styles.detailsColumn}>{props.children}</div>
  </div>
)
