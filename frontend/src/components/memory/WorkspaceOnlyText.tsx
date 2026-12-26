import type { Component } from 'solid-js'
import type { WorkspaceOnly } from './memoryQuestions'
import { Show } from 'solid-js'
import * as styles from './memory.css'

const LABEL = 'Allow for This Workspace Only'

/** What a screen reader reads for the entry of the menu: its name, and then what happens to the entry of the question. */
export function workspaceOnlyNames(only: WorkspaceOnly): { 'aria-label': string, 'aria-description': string | undefined } {
  return { 'aria-label': LABEL, 'aria-description': only.stays }
}

/** The entry **Allow for This Workspace Only** of a menu. The second line stands there only for a changed entry. */
export const WorkspaceOnlyText: Component<{ only: WorkspaceOnly }> = props => (
  <span class={styles.choiceText}>
    <span>{LABEL}</span>
    <Show when={props.only.stays}>{stays => <span class={styles.choiceHint}>{stays()}</span>}</Show>
  </span>
)
