import type { Component } from 'solid-js'
import type { CommitLoss, WorktreeRemovalVerdict } from '~/generated/proto/leapmux/v1/git_pb'
import { createEffect, createSignal, createUniqueId, For, on, Show } from 'solid-js'
import { Alert } from '~/components/common/Alert'
import { dialogAlertList } from '~/styles/shared.css'
import * as styles from './ForceDeleteWarning.css'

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

/** The commits that the removal loses. `worktreeRemovalForceReasons` contains the same sentence. */
export function worktreeRemovalCommitLoss(verdict: WorktreeRemovalVerdict | undefined): CommitLoss | undefined {
  return verdict?.state.case === 'forceRequired'
    ? verdict.state.value.commitLoss
    : undefined
}

/** The reasons about the contents of the worktree, such as uncommitted changes: `reasons` without the lost commits. */
export function contentForceReasons(reasons: readonly string[], commitLoss: CommitLoss | undefined): readonly string[] {
  return commitLoss
    ? reasons.filter(reason => reason !== commitLoss.reason)
    : reasons
}

/** What the user accepts with the checkbox: each kind of loss that `reasons` states, and no other. */
function checkboxLabel({ isWorktree, reasons, commitLoss }: ForceDeleteWarningProps): string {
  if (!isWorktree)
    return 'Force delete branch and lose the commits that nothing else holds'
  if (!commitLoss)
    return 'Force delete worktree and discard uncommitted or uninspected contents'
  return contentForceReasons(reasons, commitLoss).length > 0
    ? 'Force delete worktree, discard uncommitted or uninspected contents, and lose the commits that nothing else holds'
    : 'Force delete worktree and lose the commits that nothing else holds'
}

export interface ForceDeleteCheckbox {
  id: string
  checked: boolean
  disabled?: boolean | undefined
  onChange: (checked: boolean) => void
}

export interface ForceDeleteWarningProps {
  /** Whether the deletion removes a linked worktree, or only a branch. */
  isWorktree: boolean
  /** Every reason for the force, one sentence each. */
  reasons: readonly string[]
  /** The commits that the deletion loses, which `reasons` also states. */
  commitLoss?: CommitLoss | undefined
  heading?: string | undefined
  checkbox?: ForceDeleteCheckbox | undefined
}

/**
 * Shared confirmation state for dialogs that require an explicit force-delete
 * checkbox acknowledgement, automatically resetting whenever the underlying
 * inspection snapshot changes.
 */
export function useForceDeleteConfirmation(resetSource: () => unknown) {
  const checkboxId = `force-delete-${createUniqueId()}`
  const [confirmed, setConfirmed] = createSignal(false)
  createEffect(on(resetSource, () => setConfirmed(false)))
  return { checkboxId, confirmed, setConfirmed }
}

/** Why a deletion needs the force, and the checkbox that accepts it. */
export const ForceDeleteWarning: Component<ForceDeleteWarningProps> = (props) => {
  return (
    <Show when={props.reasons.length > 0}>
      <div class={styles.container} data-testid="force-delete-warning">
        <Alert variant="warning" class={styles.callout}>
          <p class={styles.heading}>
            {props.heading ?? (props.isWorktree
              ? 'Force delete is required to remove this worktree:'
              : 'Force delete is required to delete this branch:')}
          </p>
          <ul class={dialogAlertList}>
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
              <span>{checkboxLabel(props)}</span>
            </label>
          )}
        </Show>
      </div>
    </Show>
  )
}
