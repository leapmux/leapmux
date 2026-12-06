import type { DestinationHistory } from './setupHistory'
import type { StatusMeta } from './setupPresentation'
import type { SetupResultSummary } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import * as styles from './DeveloperTools.css'
import { StatusBadge } from './SetupChoices'
import { formatBatchHeading } from './setupPresentation'

export interface HistoryBatchRow {
  batch: SetupBatch
  created: number
  destinations: {
    label: string
    summary: SetupResultSummary | undefined
  }[]
}

function batchBadge(machines: HistoryBatchRow['destinations']): StatusMeta {
  if (machines.some(m => m.summary && m.summary.outstandingItems > 0))
    return { label: 'Needs attention', variant: 'warning' }
  if (machines.length > 0 && machines.every(m => !!m.summary && m.summary.outstandingItems === 0))
    return { label: 'Completed', variant: 'success' }
  return { label: 'Pending status' }
}

export function SetupHistoryDialog(props: {
  busy: boolean
  error?: string | undefined
  historyError?: string | undefined
  invalidHistory: string[]
  historyRows: HistoryBatchRow[]
  unGrouped: DestinationHistory[]
  onViewMembers: (members: SetupMember[]) => void
  onForgetBatch: (batch: SetupBatch) => void
  onRefresh: () => void
  onClose: () => void
}) {
  const totalUnlinked = () => props.unGrouped.reduce((sum, h) => sum + h.members.length, 0)
  const autoOpenUnlinked = () => (props.historyRows.length === 0 && totalUnlinked() > 0) || props.unGrouped.some(h => !!h.error)

  return (
    <Dialog title="Setup history" wide busy={props.busy} onClose={props.onClose}>
      <section class={styles.dialogBody}>
        <Show when={props.historyError}>
          {message => <Alert variant="error">{message()}</Alert>}
        </Show>
        <Show when={!props.historyError && props.error}>
          {message => <Alert variant="error">{message()}</Alert>}
        </Show>
        <For each={props.invalidHistory}>
          {id => (
            <Alert variant="error">
              {`Batch ${id} contains invalid setup history. Use the unlinked machine operations below to check its operations.`}
            </Alert>
          )}
        </For>

        <Show when={!props.historyError}>
          <Show
            when={props.historyRows.length > 0 || totalUnlinked() > 0 || props.unGrouped.some(h => !!h.error)}
            fallback={<p class={styles.metadata}>No setup history yet.</p>}
          >
            <For each={props.historyRows}>
              {({ batch: b, created, destinations: machines }) => (
                <article class={styles.changeCard}>
                  <div class={styles.listRowHeader}>
                    <div>
                      <strong>
                        {created > 0
                          ? <time dateTime={new Date(created).toISOString()}>{formatBatchHeading(created, b.batchId)}</time>
                          : formatBatchHeading(created, b.batchId)}
                      </strong>
                      <Show when={created <= 0}>
                        <div><code class={styles.monoPath}>{b.batchId}</code></div>
                      </Show>
                    </div>
                    <StatusBadge meta={batchBadge(machines)} />
                  </div>
                  <ul>
                    <For each={machines}>
                      {machine => (
                        <li class={styles.metadata}>
                          {machine.label}
                          {' · '}
                          {machine.summary
                            ? (machine.summary.outstandingItems === 0
                                ? '0 remaining steps'
                                : `${machine.summary.outstandingItems} remaining steps`)
                            : 'Awaiting machine status'}
                        </li>
                      )}
                    </For>
                  </ul>
                  <div class={styles.actions}>
                    <ConfirmButton
                      class="ghost"
                      disabled={props.busy}
                      confirmLabel="Remove grouping from this browser?"
                      onClick={() => props.onForgetBatch(b)}
                    >
                      Remove local grouping
                    </ConfirmButton>
                    <button
                      type="button"
                      class="outline"
                      aria-label={`View results for ${b.destinations.length} ${b.destinations.length === 1
                        ? 'machine'
                        : 'machines'}`}
                      onClick={() => props.onViewMembers(b.destinations)}
                    >
                      View results
                    </button>
                  </div>
                </article>
              )}
            </For>

            <Show when={totalUnlinked() > 0 || props.unGrouped.some(h => !!h.error)}>
              <details open={autoOpenUnlinked()}>
                <summary class={styles.summaryTrigger}>{`Unlinked machine operations (${totalUnlinked()})`}</summary>
                <div class={styles.detailsPanel}>
                  <p class={styles.metadata}>
                    These operations have no saved grouping in this browser. An offline machine may hold more results.
                  </p>
                  <For each={props.unGrouped}>
                    {h => (
                      <Show when={h.members.length > 0 || h.error}>
                        <section class={styles.changeCard}>
                          <strong>{h.destination.label}</strong>
                          <Show when={h.error}><Alert variant="warning">{h.error}</Alert></Show>
                          <div class={styles.actions}>
                            <For each={h.members}>
                              {m => (
                                <button
                                  type="button"
                                  class="outline"
                                  onClick={() => props.onViewMembers([m])}
                                >
                                  {m.operationId}
                                </button>
                              )}
                            </For>
                          </div>
                        </section>
                      </Show>
                    )}
                  </For>
                </div>
              </details>
            </Show>
          </Show>
        </Show>
      </section>

      <footer class={actionsFooter}>
        <button type="button" class="outline" disabled={props.busy} onClick={() => props.onRefresh()}>Refresh</button>
        <button type="button" disabled={props.busy} onClick={() => props.onClose()}>Close</button>
      </footer>
    </Dialog>
  )
}
