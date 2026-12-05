import type { SetupDestination } from '~/api/developerTools'
import type { PreviewSetupResponse, SetupIntent, SetupResource } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, For, on, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { SetupAction, SetupOutcome, SetupRecovery, SetupState } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'

export interface ReviewedDestination {
  destination: SetupDestination
  intent?: SetupIntent
  preview?: PreviewSetupResponse
  error?: string
}
export function mayRepair(resource: SetupResource) {
  return resource.state === SetupState.MODIFIED || resource.state === SetupState.UNMANAGED
}
export function SetupReview(props: { rows: ReviewedDestination[], disabled: boolean, allowApply?: boolean, onHistory?: () => void, onEdit: () => void, onApply: () => void, onRepair?: ((host: SetupDestination, resource: SetupResource, intent: SetupIntent, trigger: HTMLButtonElement) => void) | undefined, onInspectProfile: (host: SetupDestination) => void }) {
  let heading!: HTMLHeadingElement
  createEffect(on(() => props.rows, () => heading.focus()))
  const actions = () => props.rows.flatMap(r => r.preview?.changes.filter(c => c.actionable) ?? [])
  return (
    <>
      <h3 ref={heading} tabIndex={-1}>Review changes</h3>
      <For each={props.rows}>
        {r => (
          <section class={styles.card}>
            <h4>{r.destination.label}</h4>
            <Show when={r.destination.workerId}><code class={styles.metadata}>{r.destination.workerId}</code></Show>
            <Show when={r.error}><p role="status">{r.error}</p></Show>
            <For each={r.preview?.notes}>{note => <p>{note}</p>}</For>
            <For each={r.preview?.changes}>
              {change => (
                <article class={styles.item}>
                  <strong>{change.summary}</strong>
                  <Show when={change.outcome && change.outcome !== SetupOutcome.NOT_STARTED}>
                    <p class={styles.metadata}>{SetupOutcome[change.outcome].toLowerCase().replaceAll('_', ' ')}</p>
                  </Show>
                  <For each={change.paths}>{path => <div><code>{path}</code></div>}</For>
                  <Show when={change.before}>
                    <div>
                      Before ·
                      {change.before}
                    </div>
                  </Show>
                  <Show when={change.after}>
                    <div>
                      After ·
                      {change.after}
                    </div>
                  </Show>
                  <For each={change.filesJoiningUpdates}>
                    {path => (
                      <div>
                        Joins startup updates ·
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <For each={change.filesLeavingUpdates}>
                    {path => (
                      <div>
                        Leaves startup updates ·
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <For each={change.retainedFiles}>
                    {path => (
                      <div>
                        Installed copy kept ·
                        <code>{path}</code>
                      </div>
                    )}
                  </For>
                  <Show when={change.backsUpOriginal}><p>Apply will save a backup of the original file.</p></Show>
                  <Show when={change.diff}><pre class={styles.pre}>{change.diff}</pre></Show>
                  <Show when={change.diffTruncated}><small>The destination truncated this comparison.</small></Show>
                  <Show when={change.manualCommand}><pre class={styles.pre}>{change.manualCommand}</pre></Show>
                  <Show when={props.rows.length === 1 && props.onRepair && r.intent && change.nextAction === SetupRecovery.REVIEW_EDIT && r.destination.inventory?.resources.find(f => f.id === change.resourceId)}>
                    {resource => <button type="button" class="outline" disabled={props.disabled} onClick={event => props.onRepair?.(r.destination, resource(), r.intent!, event.currentTarget)}>Review local file</button>}
                  </Show>
                  <Show when={change.nextAction === SetupRecovery.RESOLVE_PROFILE}>
                    <button type="button" class="outline" disabled={props.disabled} onClick={() => props.onInspectProfile(r.destination)}>Inspect profile</button>
                  </Show>
                </article>
              )}
            </For>
            <Show when={r.preview && !r.preview.changes.length}><p>No changes to apply.</p></Show>
          </section>
        )}
      </For>
      <div class={actionsFooter}>
        <Show when={props.rows.some(r => r.error) && props.onHistory}>{history => <button type="button" class="outline" disabled={props.disabled} onClick={history()}>Earlier results</button>}</Show>
        <button type="button" class="outline" disabled={props.disabled} onClick={() => props.onEdit()}>Edit selection</button>
        <button type="button" disabled={props.disabled || props.allowApply === false || !actions().length} onClick={() => props.onApply()}>
          {actions().length && actions().every(c => c.action === SetupAction.MANUAL_STEP)
            ? 'Save manual step'
            : 'Apply selected'}
        </button>
      </div>
    </>
  )
}
