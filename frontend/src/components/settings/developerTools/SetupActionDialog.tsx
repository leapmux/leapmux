import type { MemberResult } from './setupHistory'
import type { BackupComparison } from './SetupResults'
import type { ReviewedDestination } from './SetupReview'
import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { InspectSetupResponse, SetupChange, SetupIntent, SetupResource, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, Match, on, onMount, Show, Switch } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { SetupAction, SetupMode } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
import { SetupChoices } from './SetupChoices'
import { SetupResults } from './SetupResults'
import { reviewActionableChanges, SetupReview } from './SetupReview'

export type ActionModalStep = 'uninstall' | 'review' | 'results'

export function SetupActionDialog(props: {
  step: ActionModalStep
  busy: boolean
  error?: string | undefined
  historyError?: string | undefined
  hasInvalidHistory?: boolean | undefined
  onClose: () => void
  // Uninstall step props
  uninstallMode?: SetupMode | undefined
  uninstallTask?: Overrides | undefined
  uninstallHosts?: InspectSetupResponse[] | undefined
  uninstallOverrides?: Overrides | undefined
  onChangeUninstallOverrides?: ((next: Overrides) => void) | undefined
  onPreviewUninstall?: (() => void) | undefined
  // Review step props
  reviewRows: ReviewedDestination[]
  allowApply: boolean
  reviewEditLabel: string
  onReviewEdit: () => void
  onReviewApply: () => void
  onReviewRepair?: ((host: SetupDestination, resource: SetupResource, intent: SetupIntent, trigger: HTMLButtonElement) => void) | undefined
  onReviewInspectProfile: (host: SetupDestination) => void
  // Results step props
  resultRows: MemberResult[]
  unappliedRows: ReviewedDestination[]
  comparison?: BackupComparison | undefined
  backToBatch?: (() => void) | undefined
  onResultInspect: (entry: ReviewedDestination, change: SetupChange | undefined, trigger: HTMLButtonElement) => void
  onResultRecover: (result: MemberResult, item: SetupResultItem | undefined, trigger: HTMLButtonElement) => void
  onResultCompare: (row: MemberResult, id: string) => void
  onResultRetire: (row: MemberResult) => void
  onResultRefresh: () => void
  onResultDone: () => void
  onOpenHistory: () => void
}) {
  let headingEl: HTMLHeadingElement | undefined

  const focusHeading = () => {
    queueMicrotask(() => headingEl?.focus())
  }

  onMount(focusHeading)
  createEffect(on(() => [props.step, props.reviewRows] as const, focusHeading, { defer: true }))

  const title = () => {
    if (props.step === 'uninstall') {
      return props.uninstallMode === SetupMode.UNINSTALL_SKILLS
        ? 'Uninstall Agent Skills'
        : 'Uninstall shell completion'
    }
    if (props.step === 'review')
      return 'Review changes'
    return 'Setup results'
  }

  const actionable = () => reviewActionableChanges(props.reviewRows)

  return (
    <Dialog
      title={title()}
      wide
      busy={props.busy}
      headingTabIndex={-1}
      headingRef={(el) => { headingEl = el }}
      onClose={props.onClose}
    >
      <section class={styles.dialogBody}>
        <Show when={props.historyError}>
          {message => <Alert variant="error">{message()}</Alert>}
        </Show>
        <Show when={!props.historyError && props.error}>
          {message => <Alert variant="error">{message()}</Alert>}
        </Show>
        <Show when={props.step === 'review' && props.hasInvalidHistory && !props.historyError}>
          <Alert variant="warning">
            Setup history contains invalid batches. Open History to inspect the saved IDs before applying.
          </Alert>
        </Show>

        <Switch>
          <Match when={props.step === 'uninstall'}>
            <SetupChoices
              task={props.uninstallTask}
              mode={props.uninstallMode ?? SetupMode.UNINSTALL_SKILLS}
              hosts={props.uninstallHosts ?? []}
              overrides={props.uninstallOverrides ?? {}}
              disabled={props.busy}
              onChange={next => props.onChangeUninstallOverrides?.(next)}
            />
          </Match>
          <Match when={props.step === 'review'}>
            <SetupReview
              rows={props.reviewRows}
              disabled={props.busy}
              allowApply={props.allowApply}
              standaloneHeading={false}
              hideFooter
              editLabel={props.reviewEditLabel}
              onRepair={props.onReviewRepair}
              onInspectProfile={props.onReviewInspectProfile}
              onEdit={props.onReviewEdit}
              onApply={props.onReviewApply}
              onHistory={props.onOpenHistory}
            />
          </Match>
          <Match when={props.step === 'results'}>
            <SetupResults
              rows={props.resultRows}
              unapplied={props.unappliedRows}
              comparison={props.comparison}
              backToBatch={props.backToBatch}
              disabled={props.busy}
              standaloneHeading={false}
              hideFooter
              inspect={props.onResultInspect}
              recover={props.onResultRecover}
              compare={props.onResultCompare}
              retire={props.onResultRetire}
              refresh={props.onResultRefresh}
              history={props.onOpenHistory}
              status={props.onResultDone}
            />
          </Match>
        </Switch>
      </section>

      <footer class={actionsFooter}>
        <Switch>
          <Match when={props.step === 'uninstall'}>
            <button type="button" class="outline" disabled={props.busy} onClick={() => props.onClose()}>
              Cancel
            </button>
            <button
              type="button"
              data-setup-entry="review-uninstall"
              disabled={props.busy || !(props.uninstallHosts?.length)}
              onClick={() => props.onPreviewUninstall?.()}
            >
              Review removal…
            </button>
          </Match>
          <Match when={props.step === 'review'}>
            <Show when={props.reviewRows.some(r => r.error) || !props.allowApply}>
              <button type="button" class="outline" disabled={props.busy} onClick={() => props.onOpenHistory()}>
                History
              </button>
            </Show>
            <button type="button" class="outline" disabled={props.busy} onClick={() => props.onReviewEdit()}>
              {props.reviewEditLabel}
            </button>
            <button
              type="button"
              disabled={props.busy || !props.allowApply || !actionable().length}
              onClick={() => props.onReviewApply()}
            >
              {actionable().length && actionable().every(c => c.action === SetupAction.MANUAL_STEP)
                ? 'Save manual step'
                : 'Apply changes'}
            </button>
          </Match>
          <Match when={props.step === 'results'}>
            <Show when={props.backToBatch}>
              {back => <button type="button" class="outline" onClick={back()}>All machine results</button>}
            </Show>
            <button type="button" class="outline" disabled={props.busy} onClick={() => props.onResultRefresh()}>
              Refresh
            </button>
            <button type="button" class="outline" disabled={props.busy} onClick={() => props.onOpenHistory()}>
              History
            </button>
            <button type="button" disabled={props.busy} onClick={() => props.onResultDone()}>
              Done
            </button>
          </Match>
        </Switch>
      </footer>
    </Dialog>
  )
}
