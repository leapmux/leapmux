import type { SetupDestination } from '~/api/developerTools'
import type { PreviewSetupResponse, SetupIntent, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import FilePen from 'lucide-solid/icons/file-pen'
import Plus from 'lucide-solid/icons/plus'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import Terminal from 'lucide-solid/icons/terminal'
import Trash from 'lucide-solid/icons/trash'
import { createEffect, For, on, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Icon } from '~/components/common/Icon'
import { SetupAction, SetupOutcome, SetupRecovery, SetupState } from '~/generated/proto/leapmux/v1/setup_pb'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { StatusBadge } from './SetupChoices'
import { SetupDiffView } from './SetupDiffView'
import { outcomeMeta } from './setupPresentation'

export interface ReviewedDestination {
  destination: SetupDestination
  intent?: SetupIntent
  preview?: PreviewSetupResponse
  error?: string
}

export function mayRepair(resource: SetupResource) {
  return resource.state === SetupState.MODIFIED || resource.state === SetupState.UNMANAGED
}

function actionIcon(action: SetupAction) {
  switch (action) {
    case SetupAction.REMOVE_OWNED:
      return Trash
    case SetupAction.EDIT_PROFILE:
    case SetupAction.KEEP_EDIT:
      return FilePen
    case SetupAction.BACK_UP_AND_REPLACE:
    case SetupAction.VERIFY_SHELL:
    case SetupAction.SUGGESTIONS:
      return RefreshCw
    case SetupAction.MANUAL_STEP:
      return Terminal
    default:
      return Plus
  }
}

export function reviewActionableChanges(rows: ReviewedDestination[]) {
  return rows.flatMap(r => r.preview?.changes.filter(c => c.actionable) ?? [])
}

export function SetupReview(props: {
  rows: ReviewedDestination[]
  disabled: boolean
  allowApply?: boolean
  standaloneHeading?: boolean
  hideFooter?: boolean
  editLabel?: string
  onHistory?: () => void
  onEdit: () => void
  onApply: () => void
  onRepair?: ((host: SetupDestination, resource: SetupResource, intent: SetupIntent, trigger: HTMLButtonElement) => void) | undefined
  onInspectProfile: (host: SetupDestination) => void
}) {
  let heading: HTMLHeadingElement | undefined
  createEffect(on(() => props.rows, () => {
    if (props.standaloneHeading !== false)
      heading?.focus()
  }))
  const actions = () => reviewActionableChanges(props.rows)

  return (
    <>
      <Show when={props.standaloneHeading !== false}>
        <h3 ref={(el) => { heading = el }} tabIndex={-1} class={styles.focusHeading}>Review changes</h3>
      </Show>
      <For each={props.rows}>
        {r => (
          <section class={styles.changeCard}>
            <div class={styles.listRowHeader}>
              <strong>{r.destination.label}</strong>
              <Show when={r.destination.workerId}><code class={styles.monoPath}>{r.destination.workerId}</code></Show>
            </div>
            <Show when={r.error}><p role="status">{r.error}</p></Show>
            <For each={r.preview?.notes}>{note => <p class={styles.metadata}>{note}</p>}</For>
            <For each={r.preview?.changes}>
              {change => (
                <article class={styles.fileRow}>
                  <div class={styles.fileRowHeader}>
                    <span class={styles.inlineCheckRow}>
                      <Icon icon={actionIcon(change.action)} size="xs" aria-hidden="true" />
                      <strong>{change.summary}</strong>
                    </span>
                    <div class={styles.actions}>
                      <Show when={change.backsUpOriginal}>
                        <span class="badge outline">Backup saved</span>
                      </Show>
                      <Show when={change.outcome && change.outcome !== SetupOutcome.NOT_STARTED}>
                        <StatusBadge meta={outcomeMeta(change.outcome)} />
                      </Show>
                    </div>
                  </div>
                  <For each={change.paths}>{path => <div><code class={styles.monoPath}>{path}</code></div>}</For>
                  <Show when={change.before}>
                    <div class={styles.metadata}>{`Before · ${change.before}`}</div>
                  </Show>
                  <Show when={change.after}>
                    <div class={styles.metadata}>{`After · ${change.after}`}</div>
                  </Show>
                  <For each={change.filesJoiningUpdates}>
                    {path => (
                      <div class={styles.metadata}>
                        {'Joins startup updates · '}
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <For each={change.filesLeavingUpdates}>
                    {path => (
                      <div class={styles.metadata}>
                        {'Leaves startup updates · '}
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <For each={change.retainedFiles}>
                    {path => (
                      <div class={styles.metadata}>
                        {'Installed copy kept · '}
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <Show when={change.backsUpOriginal}>
                    <p class={styles.metadata}>Apply will save a backup of the original file.</p>
                  </Show>
                  <Show when={change.diff}>
                    <SetupDiffView diff={change.diff} truncated={change.diffTruncated} />
                  </Show>
                  <Show when={change.manualCommand}>
                    <CommandSnippet command={change.manualCommand} copyLabel="Copy shell step" />
                  </Show>
                  <Show when={props.rows.length === 1 && props.onRepair && r.intent && change.nextAction === SetupRecovery.REVIEW_EDIT && r.destination.inventory?.resources.find(f => f.id === change.resourceId)}>
                    {resource => (
                      <div class={styles.actions}>
                        <button
                          type="button"
                          class="outline"
                          disabled={props.disabled}
                          onClick={event => props.onRepair?.(r.destination, resource(), r.intent!, event.currentTarget)}
                        >
                          Resolve conflict…
                        </button>
                      </div>
                    )}
                  </Show>
                  <Show when={change.nextAction === SetupRecovery.RESOLVE_PROFILE}>
                    <div class={styles.actions}>
                      <button
                        type="button"
                        class="outline"
                        disabled={props.disabled}
                        onClick={() => props.onInspectProfile(r.destination)}
                      >
                        Inspect profile
                      </button>
                    </div>
                  </Show>
                </article>
              )}
            </For>
            <Show when={r.preview && !r.preview.changes.length}>
              <p class={styles.metadata}>No changes to apply.</p>
            </Show>
          </section>
        )}
      </For>
      <Show when={!props.hideFooter}>
        <div class={actionsFooter}>
          <Show when={(props.rows.some(r => r.error) || props.allowApply === false) && props.onHistory}>
            {history => <button type="button" class="outline" disabled={props.disabled} onClick={history()}>History</button>}
          </Show>
          <button type="button" class="outline" disabled={props.disabled} onClick={() => props.onEdit()}>
            {props.editLabel ?? 'Edit selection'}
          </button>
          <button type="button" disabled={props.disabled || props.allowApply === false || !actions().length} onClick={() => props.onApply()}>
            {actions().length && actions().every(c => c.action === SetupAction.MANUAL_STEP)
              ? 'Save manual step'
              : 'Apply changes'}
          </button>
        </div>
      </Show>
    </>
  )
}
