import type { MemberResult } from './setupHistory'
import type { BackupComparison } from './SetupResults'
import type { ReviewedDestination } from './SetupReview'
import type { Overrides } from './sharedChoices'
import type { SetupDestination } from '~/api/developerTools'
import type { DialogCloseHandler } from '~/components/common/Dialog'
import type { InspectSetupResponse, SetupChange, SetupIntent, SetupResource, SetupResultItem } from '~/generated/proto/leapmux/v1/setup_pb'
import { createEffect, Match, on, Show, Switch } from 'solid-js'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { Alert } from '~/components/common/Alert'
import { Dialog } from '~/components/common/Dialog'
import { SetupAction, SetupMode } from '~/generated/proto/leapmux/v1/setup_pb'
import * as styles from './DeveloperTools.css'
import { SetupChoices } from './SetupChoices'
import { SetupErrorAlert } from './SetupPrimitives'
import { SetupResults } from './SetupResults'
import { reviewActionableChanges, SetupReview } from './SetupReview'

export type ActionModalStep = 'uninstall' | 'review' | 'results'

export interface UninstallStepProps {
  mode: SetupMode
  task: Overrides
  hosts: InspectSetupResponse[]
  overrides: Overrides
  onChangeOverrides: (next: Overrides) => void
  onPreview: () => void
}

export function SetupActionDialog(props: {
  step: ActionModalStep
  busy: boolean
  error?: string | undefined
  historyError?: string | undefined
  hasInvalidHistory?: boolean | undefined
  onClose: DialogCloseHandler
  uninstall?: UninstallStepProps | undefined
  reviewRows: ReviewedDestination[]
  allowApply: boolean
  reviewEditLabel: string
  onReviewEdit: () => void
  onReviewApply: () => void
  onReviewRepair?: ((host: SetupDestination, resource: SetupResource, intent: SetupIntent, trigger: HTMLButtonElement) => void) | undefined
  onReviewInspectProfile: (host: SetupDestination) => void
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

  createEffect(on(() => [props.step, props.reviewRows] as const, focusHeading, { defer: true }))

  const uninstallMode = () => props.uninstall?.mode ?? SetupMode.UNINSTALL_SKILLS

  const title = () => {
    if (props.step === 'uninstall') {
      return uninstallMode() === SetupMode.UNINSTALL_SKILLS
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
      initialFocus={() => headingEl}
      onClose={props.onClose}
    >
      <section class={styles.dialogBody}>
        <SetupErrorAlert historyError={props.historyError} error={props.error} />
        <Show when={props.step === 'review' && props.hasInvalidHistory && !props.historyError}>
          <Alert variant="warning">
            Setup history contains invalid batches. Open History to inspect the saved IDs before applying.
          </Alert>
        </Show>

        <Switch>
          <Match when={props.step === 'uninstall'}>
            <SetupChoices
              task={props.uninstall?.task}
              mode={uninstallMode()}
              hosts={props.uninstall?.hosts ?? []}
              overrides={props.uninstall?.overrides ?? {}}
              disabled={props.busy}
              onChange={next => props.uninstall?.onChangeOverrides(next)}
            />
          </Match>
          <Match when={props.step === 'review'}>
            <SetupReview
              rows={props.reviewRows}
              disabled={props.busy}
              standaloneHeading={false}
              hideFooter
              onRepair={props.onReviewRepair}
              onInspectProfile={props.onReviewInspectProfile}
            />
          </Match>
          <Match when={props.step === 'results'}>
            <SetupResults
              rows={props.resultRows}
              unapplied={props.unappliedRows}
              comparison={props.comparison}
              disabled={props.busy}
              standaloneHeading={false}
              hideFooter
              inspect={props.onResultInspect}
              recover={props.onResultRecover}
              compare={props.onResultCompare}
              retire={props.onResultRetire}
            />
          </Match>
        </Switch>
      </section>

      <footer class={actionsFooter}>
        <Switch>
          <Match when={props.step === 'uninstall'}>
            <button type="button" class="outline" disabled={props.busy} onClick={() => void props.onClose()}>
              Cancel
            </button>
            <button
              type="button"
              data-setup-entry="review-uninstall"
              disabled={props.busy || !(props.uninstall?.hosts.length)}
              onClick={() => props.uninstall?.onPreview()}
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
              {back => (
                <button type="button" class="outline" disabled={props.busy} onClick={() => back()()}>
                  All machine results
                </button>
              )}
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
