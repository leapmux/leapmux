import type { MemberResult } from './setupHistory'
import type { ReviewedDestination } from './SetupReview'
import type { SetupChange, SetupReceipt, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import { For, onMount, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { SetupOutcome, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { useCopyButton } from '~/hooks/useCopyButton'
import * as styles from './DeveloperTools.css'
import { hasFinished, latestVerification, settledVerification, verificationReceipt, verificationRecovery } from './setupHistory'

const recoveryLabels: Record<SetupRecovery, string> = {
  [SetupRecovery.UNSPECIFIED]: '',
  [SetupRecovery.VERIFY]: 'Verify both commands',
  [SetupRecovery.REVIEW_EDIT]: 'Review local file',
  [SetupRecovery.MANUAL_LINK]: 'Check manual link',
  [SetupRecovery.RESOLVE_PROFILE]: 'Inspect profile',
  [SetupRecovery.REINSPECT]: 'Refresh status',
  [SetupRecovery.RECONNECT]: 'Reconnect',
  [SetupRecovery.RESUME]: 'Resume approved changes',
  [SetupRecovery.REVIEW_AGAIN]: 'Review remaining changes',
  [SetupRecovery.REVIEW_MARKER]: 'Review remaining skill update',
}
function outcomeText(outcome: SetupOutcome) {
  return SetupOutcome[outcome]?.toLowerCase().replaceAll('_', ' ')
}
function recoveryAction(receipt: SetupReceipt | undefined, item: SetupResultItem): SetupRecovery {
  return receipt && verificationReceipt(receipt)
    ? verificationRecovery(receipt, item)
    : item.nextAction
}
function recoveryLabel(action: SetupRecovery, verifying: boolean): string {
  return verifying && action === SetupRecovery.VERIFY
    ? 'Retry verification'
    : recoveryLabels[action]
}
function blocked(change: SetupChange) {
  return change.nextAction !== SetupRecovery.UNSPECIFIED || change.outcome === SetupOutcome.NEEDS_REVIEW || change.outcome === SetupOutcome.FAILED || change.outcome === SetupOutcome.NEEDS_PERMISSION
}
function ManualStep(props: { command: string }) {
  const copy = useCopyButton(() => props.command)
  return (
    <>
      <pre class={styles.pre}>{props.command}</pre>
      <button type="button" class="outline" onClick={() => void copy.copy()}>
        {copy.copied()
          ? 'Copied'
          : 'Copy shell step'}
      </button>
    </>
  )
}
export function SetupResults(props: {
  rows: MemberResult[]
  unapplied?: ReviewedDestination[]
  inspect?: (entry: ReviewedDestination, change: SetupChange | undefined, trigger: HTMLButtonElement) => void
  disabled: boolean
  recover: (result: MemberResult, item: SetupResultItem | undefined, trigger: HTMLButtonElement) => void
  compare: (row: MemberResult, id: string) => void
  retire: (row: MemberResult) => void
  refresh: () => void
  comparison?: string | undefined
  backToBatch?: (() => void) | undefined
  history: () => void
  status: () => void
}) {
  let heading!: HTMLHeadingElement
  onMount(() => heading.focus())
  const remaining = () => props.rows.filter(row => !hasFinished(row)).length + (props.unapplied?.filter(r => r.error || r.preview?.changes.some(blocked)).length ?? 0)
  return (
    <>
      <h3 ref={heading} tabIndex="-1">Results by destination</h3>
      <p>
        {remaining()}
        {' '}
        of
        {' '}
        {props.rows.length + (props.unapplied?.length ?? 0)}
        {' '}
        destinations have steps to review.
      </p>
      <For each={props.rows}>
        {row => (
          <section class={styles.card}>
            <h4>{row.label}</h4>
            <Show when={row.member.workerId}>
              <div class={styles.metadata}>
                Worker ·
                <code>{row.member.workerId}</code>
              </div>
            </Show>
            <code>{row.member.operationId}</code>
            <Show when={row.error}><p role="status">{row.error}</p></Show>
            <Show when={!row.receipt}>
              <p>The destination has not confirmed this operation.</p>
              <button type="button" class="outline" disabled={props.disabled || !row.member.recoveryScopeId} onClick={() => props.retire(row)}>Check admission and retire an unstarted operation</button>
            </Show>
            <Show when={row.receipt?.state === SetupRunState.RETIRED}><p>The destination retired this operation before it started.</p></Show>
            <Show when={row.receipt?.state === SetupRunState.IN_PROGRESS}><p role="status">The operation is still running.</p></Show>
            <Show when={!row.error && row.receipt?.state !== SetupRunState.IN_PROGRESS && !verificationReceipt(row.receipt) && row.receipt?.items.some(item => item.nextAction === SetupRecovery.RESUME)}><button type="button" disabled={props.disabled} onClick={event => props.recover(row, undefined, event.currentTarget)}>Resume approved changes</button></Show>
            <For each={row.receipt?.items}>
              {(item, index) => (
                <article class={styles.item}>
                  <strong>{item.detail || outcomeText(item.outcome)}</strong>
                  <div class={styles.metadata}>{outcomeText(item.outcome)}</div>
                  <For each={item.paths}>{path => <div><code>{path}</code></div>}</For>
                  <Show when={item.successorOperationId}>
                    <div>
                      Successor operation ·
                      <code>{item.successorOperationId}</code>
                    </div>
                    <Show when={item.successorUnitId}>
                      <div>
                        Successor unit ·
                        <code>{item.successorUnitId}</code>
                      </div>
                    </Show>
                  </Show>
                  <Show when={item.backupPath}>
                    <div>
                      Backup ·
                      <code>{item.backupPath}</code>
                    </div>
                  </Show>
                  <Show when={item.backupResourceId}><button type="button" class="outline" disabled={props.disabled} onClick={() => props.compare(row, item.backupResourceId)}>Compare with backup</button></Show>
                  <Show when={item.manualCommand}><ManualStep command={item.manualCommand} /></Show>
                  <Show when={!row.error && row.receipt?.state !== SetupRunState.IN_PROGRESS && recoveryAction(row.receipt, item) !== SetupRecovery.UNSPECIFIED && (item.nextAction !== SetupRecovery.RESUME || verificationReceipt(row.receipt)) && !settledVerification(row.parentReceipt, item.resourceId, item.expectedRevision) && !latestVerification(row, item)}>
                    <button
                      type="button"
                      class="outline"
                      data-setup-entry={`receipt:${row.member.workerId ?? 'desktop'}:${row.member.operationId}:${index()}`}
                      disabled={props.disabled}
                      onClick={event => props.recover(row, item, event.currentTarget)}
                    >
                      {recoveryLabel(recoveryAction(row.receipt, item), verificationReceipt(row.receipt))}
                    </button>
                  </Show>
                </article>
              )}
            </For>
            <For each={row.verifications}>
              {attempt => (
                <article class={styles.item}>
                  <strong>Verification</strong>
                  {' '}
                  <code>{attempt.member.operationId}</code>
                  <Show when={attempt.error}><p>{attempt.error}</p></Show>
                  <Show when={!attempt.receipt}>
                    <button type="button" class="outline" disabled={props.disabled || !attempt.member.recoveryScopeId} onClick={() => props.retire(attempt)}>Check verification admission</button>
                  </Show>
                  <Show when={attempt.receipt?.state === SetupRunState.RETIRED}><p>Verification retired before it started.</p></Show>
                  <For each={attempt.receipt?.items}>
                    {(item, index) => (
                      <div>
                        <p>{item.detail || outcomeText(item.outcome)}</p>
                        <Show when={row.receipt && latestVerification(row, item) === attempt && recoveryAction(attempt.receipt, item) !== SetupRecovery.UNSPECIFIED && !settledVerification(attempt.parentReceipt, item.resourceId, item.expectedRevision)}>
                          <button
                            type="button"
                            class="outline"
                            data-setup-entry={`verification:${row.member.workerId ?? 'desktop'}:${row.member.operationId}:${attempt.member.operationId}:${index()}`}
                            disabled={props.disabled}
                            onClick={event => props.recover(row, item, event.currentTarget)}
                          >
                            {recoveryLabel(recoveryAction(attempt.receipt, item), true)}
                          </button>
                        </Show>
                      </div>
                    )}
                  </For>
                </article>
              )}
            </For>
          </section>
        )}
      </For>
      <For each={props.unapplied}>
        {entry => (
          <section class={styles.card}>
            <h4>{entry.destination.label}</h4>
            <Show when={entry.error}><p>{entry.error}</p></Show>
            <For each={entry.preview?.notes}>{note => <p>{note}</p>}</For>
            <For each={entry.preview?.changes}>
              {(change, index) => (
                <article class={styles.item}>
                  <strong>{change.summary}</strong>
                  <For each={change.paths}>{path => <div><code>{path}</code></div>}</For>
                  <Show when={blocked(change)}>
                    <button
                      type="button"
                      class="outline"
                      data-setup-entry={`excluded-change:${entry.destination.route}:${index()}`}
                      disabled={props.disabled}
                      onClick={event => props.inspect?.(entry, change, event.currentTarget)}
                    >
                      {recoveryLabels[change.nextAction] || 'Inspect destination'}
                    </button>
                  </Show>
                </article>
              )}
            </For>
            <Show when={!entry.error && !entry.preview?.changes.some(blocked)}><p>No changes were needed.</p></Show>
            <Show when={entry.error}>
              <button
                type="button"
                class="outline"
                data-setup-entry={`excluded:${entry.destination.route}`}
                disabled={props.disabled}
                onClick={event => props.inspect?.(entry, undefined, event.currentTarget)}
              >
                Inspect destination
              </button>
            </Show>
          </section>
        )}
      </For>
      <Show when={props.comparison}>{diff => <pre class={styles.pre}>{diff()}</pre>}</Show>
      <div class={actionsFooter}>
        <Show when={props.backToBatch}>{back => <button type="button" class="outline" onClick={back()}>All destination results</button>}</Show>
        <button type="button" class="outline" disabled={props.disabled} onClick={() => props.refresh()}>Refresh results</button>
        <button type="button" class="outline" disabled={props.disabled} onClick={() => props.history()}>Earlier results</button>
        <button type="button" disabled={props.disabled} onClick={() => props.status()}>Current status</button>
      </div>
    </>
  )
}
