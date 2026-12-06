import type { MemberResult } from './setupHistory'
import type { ReviewedDestination } from './SetupReview'
import type { SetupChange, SetupReceipt, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import CircleCheck from 'lucide-solid/icons/circle-check'
import { For, onMount, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Icon } from '~/components/common/Icon'
import { SetupOutcome, SetupRecovery, SetupRunState } from '~/generated/proto/leapmux/v1/setup_pb'
import { CommandSnippet } from './CommandSnippet'
import * as styles from './DeveloperTools.css'
import { SetupDiffView } from './SetupDiffView'
import { hasFinished, latestVerification, settledVerification, verificationReceipt, verificationRecovery } from './setupHistory'
import { outcomeMeta } from './setupPresentation'
import { StatusBadge } from './SetupPrimitives'

export interface BackupComparison {
  label: string
  summary: string
  paths: string[]
  diff: string
  truncated: boolean
}

const recoveryLabels: Record<SetupRecovery, string> = {
  [SetupRecovery.UNSPECIFIED]: '',
  [SetupRecovery.VERIFY]: 'Verify',
  [SetupRecovery.REVIEW_EDIT]: 'Resolve conflict…',
  [SetupRecovery.MANUAL_LINK]: 'Check manual link',
  [SetupRecovery.RESOLVE_PROFILE]: 'Inspect profile',
  [SetupRecovery.REINSPECT]: 'Refresh status',
  [SetupRecovery.RECONNECT]: 'Reconnect',
  [SetupRecovery.RESUME]: 'Resume approved changes',
  [SetupRecovery.REVIEW_AGAIN]: 'Review remaining changes',
  [SetupRecovery.REVIEW_MARKER]: 'Review remaining skill update',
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

export function SetupResults(props: {
  rows: MemberResult[]
  unapplied?: ReviewedDestination[] | undefined
  inspect?: ((entry: ReviewedDestination, change: SetupChange | undefined, trigger: HTMLButtonElement) => void) | undefined
  disabled: boolean
  standaloneHeading?: boolean | undefined
  hideFooter?: boolean | undefined
  recover: (result: MemberResult, item: SetupResultItem | undefined, trigger: HTMLButtonElement) => void
  compare: (row: MemberResult, id: string) => void
  retire: (row: MemberResult) => void
  refresh?: (() => void) | undefined
  comparison?: BackupComparison | undefined
  backToBatch?: (() => void) | undefined
  history?: (() => void) | undefined
  status?: (() => void) | undefined
}) {
  let heading: HTMLHeadingElement | undefined
  onMount(() => {
    if (props.standaloneHeading !== false)
      heading?.focus()
  })

  const totalMachines = () => props.rows.length + (props.unapplied?.length ?? 0)
  const remaining = () => props.rows.filter(row => !hasFinished(row)).length
    + (props.unapplied?.filter(r => r.error || r.preview?.changes.some(blocked)).length ?? 0)

  return (
    <>
      <Show when={props.standaloneHeading !== false}>
        <h3 ref={(el) => { heading = el }} tabIndex={-1} class={styles.focusHeading}>Setup results</h3>
      </Show>

      <div class={styles.resultHeader}>
        <Show
          when={remaining() === 0}
          fallback={<span>{`${remaining()} of ${totalMachines()} machines need follow-up`}</span>}
        >
          <Icon icon={CircleCheck} size="sm" aria-hidden="true" />
          <span>All changes applied</span>
        </Show>
      </div>

      <For each={props.rows}>
        {(row) => {
          const successorItems = () => (row.receipt?.items ?? []).filter(i => i.successorOperationId)
          return (
            <section class={styles.changeCard}>
              <div class={styles.rowBetween}>
                <strong>{row.label}</strong>
                <Show when={row.member.workerId}><code class={styles.monoPath}>{row.member.workerId}</code></Show>
              </div>
              <Show when={row.error}><Alert variant="error">{row.error}</Alert></Show>
              <Show when={!row.receipt}>
                <p class={styles.metadata}>This machine has not confirmed the operation yet.</p>
                <div class={styles.actions}>
                  <button
                    type="button"
                    class="outline"
                    disabled={props.disabled || !row.member.recoveryScopeId}
                    onClick={() => props.retire(row)}
                  >
                    Check admission and retire an unstarted operation
                  </button>
                </div>
              </Show>
              <Show when={row.receipt?.state === SetupRunState.RETIRED}>
                <p class={styles.metadata}>This machine retired the operation before it started.</p>
              </Show>
              <Show when={row.receipt?.state === SetupRunState.IN_PROGRESS}>
                <p role="status" class={styles.metadata}>The operation is still running.</p>
              </Show>
              <Show when={!row.error && row.receipt?.state !== SetupRunState.IN_PROGRESS && !verificationReceipt(row.receipt) && row.receipt?.items.some(item => item.nextAction === SetupRecovery.RESUME)}>
                <div class={styles.actions}>
                  <button type="button" disabled={props.disabled} onClick={event => props.recover(row, undefined, event.currentTarget)}>
                    Resume approved changes
                  </button>
                </div>
              </Show>

              <For each={row.receipt?.items}>
                {(item, index) => (
                  <article class={styles.fileRow}>
                    <div class={styles.rowBetween}>
                      <strong>{item.detail || outcomeMeta(item.outcome).label}</strong>
                      <StatusBadge meta={outcomeMeta(item.outcome)} />
                    </div>
                    <For each={item.paths}>{path => <div><code class={styles.monoPath}>{path}</code></div>}</For>
                    <Show when={item.backupPath}>
                      <div class={styles.metadata}>
                        {'Backup: '}
                        <code class={styles.monoPath}>{item.backupPath}</code>
                      </div>
                    </Show>
                    <Show when={item.manualCommand}>
                      <CommandSnippet command={item.manualCommand} copyLabel="Copy shell step" />
                    </Show>
                    <div class={styles.actions}>
                      <Show when={item.backupResourceId}>
                        <button type="button" class="outline" disabled={props.disabled} onClick={() => props.compare(row, item.backupResourceId)}>
                          Compare with backup
                        </button>
                      </Show>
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
                    </div>
                  </article>
                )}
              </For>

              <For each={row.verifications}>
                {attempt => (
                  <article class={styles.fileRow}>
                    <strong>Verification</strong>
                    <Show when={attempt.error}><p class={styles.metadata}>{attempt.error}</p></Show>
                    <Show when={!attempt.receipt}>
                      <div class={styles.actions}>
                        <button
                          type="button"
                          class="outline"
                          disabled={props.disabled || !attempt.member.recoveryScopeId}
                          onClick={() => props.retire(attempt)}
                        >
                          Check verification admission
                        </button>
                      </div>
                    </Show>
                    <Show when={attempt.receipt?.state === SetupRunState.RETIRED}>
                      <p class={styles.metadata}>Verification retired before it started.</p>
                    </Show>
                    <For each={attempt.receipt?.items}>
                      {(item, index) => (
                        <div>
                          <p>{item.detail || outcomeMeta(item.outcome).label}</p>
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

              <details class={styles.technicalDetails}>
                <summary class={styles.summaryTrigger}>Technical details</summary>
                <div class={styles.detailsPanel}>
                  <div>
                    {'Operation ID: '}
                    <code>{row.member.operationId}</code>
                  </div>
                  <For each={successorItems()}>
                    {item => (
                      <>
                        <div>
                          {'Successor operation: '}
                          <code>{item.successorOperationId}</code>
                        </div>
                        <Show when={item.successorUnitId}>
                          <div>
                            {'Successor unit: '}
                            <code>{item.successorUnitId}</code>
                          </div>
                        </Show>
                      </>
                    )}
                  </For>
                  <For each={row.verifications}>
                    {attempt => (
                      <div>
                        {'Verification operation: '}
                        <code>{attempt.member.operationId}</code>
                      </div>
                    )}
                  </For>
                </div>
              </details>
            </section>
          )
        }}
      </For>

      <For each={props.unapplied}>
        {entry => (
          <section class={styles.changeCard}>
            <strong>{entry.destination.label}</strong>
            <Show when={entry.error}><Alert variant="warning">{entry.error}</Alert></Show>
            <For each={entry.preview?.notes}>{note => <p class={styles.metadata}>{note}</p>}</For>
            <For each={entry.preview?.changes}>
              {(change, index) => (
                <article class={styles.fileRow}>
                  <strong>{change.summary}</strong>
                  <For each={change.paths}>{path => <div><code class={styles.monoPath}>{path}</code></div>}</For>
                  <Show when={blocked(change)}>
                    <div class={styles.actions}>
                      <button
                        type="button"
                        class="outline"
                        data-setup-entry={`excluded-change:${entry.destination.route}:${index()}`}
                        disabled={props.disabled}
                        onClick={event => props.inspect?.(entry, change, event.currentTarget)}
                      >
                        {recoveryLabels[change.nextAction] || 'Inspect machine'}
                      </button>
                    </div>
                  </Show>
                </article>
              )}
            </For>
            <Show when={!entry.error && !entry.preview?.changes.some(blocked)}>
              <p class={styles.metadata}>No changes were needed.</p>
            </Show>
            <Show when={entry.error}>
              <div class={styles.actions}>
                <button
                  type="button"
                  class="outline"
                  data-setup-entry={`excluded:${entry.destination.route}`}
                  disabled={props.disabled}
                  onClick={event => props.inspect?.(entry, undefined, event.currentTarget)}
                >
                  Inspect machine
                </button>
              </div>
            </Show>
          </section>
        )}
      </For>

      <Show when={props.comparison}>
        {comp => (
          <section class={styles.changeCard} aria-label="Backup comparison">
            <strong>{comp().label}</strong>
            <Show when={comp().summary}><p class={styles.metadata}>{comp().summary}</p></Show>
            <For each={comp().paths}>{path => <div><code class={styles.monoPath}>{path}</code></div>}</For>
            <SetupDiffView diff={comp().diff} truncated={comp().truncated} />
          </section>
        )}
      </Show>

      <Show when={!props.hideFooter}>
        <div class={actionsFooter}>
          <Show when={props.backToBatch}>
            {back => <button type="button" class="outline" disabled={props.disabled} onClick={() => back()()}>All machine results</button>}
          </Show>
          <button type="button" class="outline" disabled={props.disabled} onClick={() => props.refresh?.()}>Refresh</button>
          <button type="button" class="outline" disabled={props.disabled} onClick={() => props.history?.()}>History</button>
          <button type="button" disabled={props.disabled} onClick={() => props.status?.()}>Done</button>
        </div>
      </Show>
    </>
  )
}
