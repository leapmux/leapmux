import type { Component } from 'solid-js'
import { For, Show } from 'solid-js'
import * as styles from './WorktreeForceWarning.css'

export interface WorktreeForceCheckbox {
  id: string
  checked: boolean
  disabled?: boolean | undefined
  label: string
  onChange: (checked: boolean) => void
}

export interface WorktreeForceWarningProps {
  reasons: readonly string[]
  heading?: string | undefined
  checkbox?: WorktreeForceCheckbox | undefined
}

export const WorktreeForceWarning: Component<WorktreeForceWarningProps> = (props) => {
  return (
    <Show when={props.reasons.length > 0}>
      <div class={styles.container} data-testid="worktree-force-warning">
        <div class={styles.callout} role="alert">
          <p class={styles.heading}>
            {props.heading ?? 'Force delete is required to remove this worktree:'}
          </p>
          <ul class={styles.list}>
            <For each={props.reasons}>
              {reason => <li>{reason}</li>}
            </For>
          </ul>
        </div>
        <Show when={props.checkbox}>
          {checkbox => (
            <label class={styles.checkboxRow} for={checkbox().id}>
              <input
                id={checkbox().id}
                type="checkbox"
                class={styles.checkboxInput}
                checked={checkbox().checked}
                disabled={checkbox().disabled}
                onChange={e => checkbox().onChange(e.currentTarget.checked)}
              />
              <span>{checkbox().label}</span>
            </label>
          )}
        </Show>
      </div>
    </Show>
  )
}
