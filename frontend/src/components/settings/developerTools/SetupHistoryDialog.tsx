import type { DestinationHistory } from './setupHistory'
import type { StatusMeta } from './setupPresentation'
import type { SetupResultSummary } from '~/generated/proto/leapmux/v1/setup_pb'
import type { SetupBatch, SetupMember } from '~/lib/developerToolsReceipts'
import { createMemo, For, Show } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { pluralize } from '~/lib/plural'
import * as styles from './DeveloperTools.css'
import { formatBatchHeading } from './setupPresentation'
import { SetupErrorAlert, StatusBadge } from './SetupPrimitives'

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
  const batchIds = createMemo(() => props.historyRows.map(r => r.batch.batchId))
  const rowById = createMemo(() => new Map(props.historyRows.map(r => [r.batch.batchId, r])))
  const unGroupedRoutes = createMemo(() => props.unGrouped.map(h => h.destination.route))
  const unGroupedByRoute = createMemo(() => new Map(props.unGrouped.map(h => [h.destination.route, h])))

  return (
    <Dialog title="Setup history" wide busy={props.busy} onClose={props.onClose}>
      <section class={styles.dialogBody}>
        <SetupErrorAlert historyError={props.historyError} error={props.error} />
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
            <For each={batchIds()}>
              {(batchId) => {
                const row = () => rowById().get(batchId)!
                const b = () => row().batch
                const created = () => row().created
                const machines = () => row().destinations
                return (
                  <article class={styles.changeCard}>
                    <div class={styles.rowBetween}>
                      <div>
                        <strong>
                          {created() > 0
                            ? <time dateTime={new Date(created()).toISOString()}>{formatBatchHeading(created(), b().batchId)}</time>
                            : formatBatchHeading(created(), b().batchId)}
                        </strong>
                        <Show when={created() <= 0}>
                          <div><code class={styles.monoPath}>{b().batchId}</code></div>
                        </Show>
                      </div>
                      <StatusBadge meta={batchBadge(machines())} />
                    </div>
                    <ul>
                      <For each={machines()}>
                        {machine => (
                          <li class={styles.metadata}>
                            {machine.label}
                            {' · '}
                            {machine.summary
                              ? pluralize(machine.summary.outstandingItems, 'remaining step')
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
                        onClick={() => props.onForgetBatch(b())}
                      >
                        Remove local grouping
                      </ConfirmButton>
                      <button
                        type="button"
                        class="outline"
                        disabled={props.busy}
                        aria-label={`View results for ${pluralize(b().destinations.length, 'machine')}`}
                        onClick={() => props.onViewMembers(b().destinations)}
                      >
                        View results
                      </button>
                    </div>
                  </article>
                )
              }}
            </For>

            <Show when={totalUnlinked() > 0 || props.unGrouped.some(h => !!h.error)}>
              <details open={autoOpenUnlinked()}>
                <summary class={styles.summaryTrigger}>{`Unlinked machine operations (${totalUnlinked()})`}</summary>
                <div class={styles.detailsPanel}>
                  <p class={styles.metadata}>
                    These operations have no saved grouping in this browser. An offline machine may hold more results.
                  </p>
                  <For each={unGroupedRoutes()}>
                    {(route) => {
                      const entry = () => unGroupedByRoute().get(route)!
                      const memberIds = createMemo(() => entry().members.map(m => m.operationId))
                      const memberById = createMemo(() => new Map(entry().members.map(m => [m.operationId, m])))
                      return (
                        <Show when={entry().members.length > 0 || entry().error}>
                          <section class={styles.changeCard}>
                            <strong>{entry().destination.label}</strong>
                            <Show when={entry().error}>{err => <Alert variant="warning">{err()}</Alert>}</Show>
                            <div class={styles.actions}>
                              <For each={memberIds()}>
                                {opId => (
                                  <button
                                    type="button"
                                    class="outline"
                                    disabled={props.busy}
                                    onClick={() => props.onViewMembers([
                                      memberById().get(opId)!,
                                    ])}
                                  >
                                    {opId}
                                  </button>
                                )}
                              </For>
                            </div>
                          </section>
                        </Show>
                      )
                    }}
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
