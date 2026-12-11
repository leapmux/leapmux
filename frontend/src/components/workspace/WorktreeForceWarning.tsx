import type { Component } from 'solid-js'
import type { WorktreeRemovalVerdict } from '~/generated/proto/leapmux/v1/git_pb'
import { createEffect, createSignal, createUniqueId, For, on, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import * as styles from './WorktreeForceWarning.css'

export const DEFAULT_FORCE_WORKTREE_CHECKBOX_LABEL = 'Force delete worktree and discard uncommitted or uninspected contents'

export function worktreeRemovalBlockedReason(verdict: WorktreeRemovalVerdict | undefined): string {
  return verdict?.state.case === 'blockedReason'
    ? verdict.state.value
    : ''
}

export function worktreeRemovalForceReasons(verdict: WorktreeRemovalVerdict | undefined): readonly string[] {
  return verdict?.state.case === 'forceRequired'
    ? verdict.state.value.reasons
    : []
}

export interface WorktreeForceCheckbox {
  id: string
  checked: boolean
  disabled?: boolean | undefined
  label?: string | undefined
  onChange: (checked: boolean) => void
}

export interface WorktreeForceWarningProps {
  reasons: readonly string[]
  heading?: string | undefined
  checkbox?: WorktreeForceCheckbox | undefined
}

/**
 * Shared confirmation state for dialogs that require an explicit force-delete
 * checkbox acknowledgement, automatically resetting whenever the underlying
 * inspection snapshot changes.
 */
export function useWorktreeForceConfirmation(resetSource: () => unknown) {
  const checkboxId = `worktree-force-${createUniqueId()}`
  const [confirmed, setConfirmed] = createSignal(false)
  createEffect(on(resetSource, () => setConfirmed(false)))
  return { checkboxId, confirmed, setConfirmed }
}

export const WorktreeForceWarning: Component<WorktreeForceWarningProps> = (props) => {
  return (
    <Show when={props.reasons.length > 0}>
      <div class={styles.container} data-testid="worktree-force-warning">
        <Alert variant="warning" class={styles.callout}>
          <p class={styles.heading}>
            {props.heading ?? 'Force delete is required to remove this worktree:'}
          </p>
          <ul class={styles.list}>
            <For each={props.reasons}>
              {reason => <li>{reason}</li>}
            </For>
          </ul>
        </Alert>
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
              <span>{checkbox().label ?? DEFAULT_FORCE_WORKTREE_CHECKBOX_LABEL}</span>
            </label>
          )}
        </Show>
      </div>
    </Show>
  )
}
