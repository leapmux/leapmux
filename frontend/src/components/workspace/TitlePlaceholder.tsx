import type { Component } from 'solid-js'
import * as styles from './TitlePlaceholder.css'

/** Stands in the place of a workspace title while the browser waits for its key. */
export const TitlePlaceholder: Component = () => (
  <span class={styles.placeholder} role="img" aria-label="Loading title" data-testid="title-placeholder" />
)
