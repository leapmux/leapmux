import type { Component } from 'solid-js'
import type { TabBusyReason } from './tabBusyProbe'
import type { TabType as TabTypeT } from '~/generated/proto/leapmux/v1/common_pb'
import type { InspectLastTabCloseResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { PathFlavor } from '~/lib/paths'
import Pin from 'lucide-solid/icons/pin'
import { createMemo, createSignal, createUniqueId, Show } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { showWarnToast } from '~/components/common/Toast'
import { BranchStatusInfo, hasPushableWork } from '~/components/workspace/BranchStatusInfo'
import {
  contentForceReasons,
  ForceDeleteWarning,
  useForceDeleteConfirmation,
  worktreeRemovalBlockedReason,
  worktreeRemovalCommitLoss,
  worktreeRemovalForceReasons,
} from '~/components/workspace/ForceDeleteWarning'
import { PushBranchButton } from '~/components/workspace/PushBranchButton'
import { LastTabCloseTarget } from '~/generated/proto/leapmux/v1/git_pb'
import { useWorkerHomeDir } from '~/hooks/useWorkerHomeDir'
import { createLogger } from '~/lib/logger'
import { flavorFromOs } from '~/lib/paths'
import { isPayloadBackedTabType } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { warningText } from '~/styles/shared.css'
import * as keepStyles from './LastTabCloseDialog.css'
import { TabBusyDetails } from './TabBusyDetails'
import { alertBanner } from './TabLauncher.css'

const log = createLogger('LastTabCloseDialog')

/**
 * `BranchStatusInfo`'s `flavor` takes no explicit undefined, so the key stays
 * omitted until the worker reports its OS. A helper (not a hoisted read)
 * keeps the spread's getter reactivity.
 */
function flavorProps(flavor: PathFlavor | undefined): { flavor?: PathFlavor } {
  return flavor === undefined
    ? {}
    : { flavor }
}

/**
 * The answer of the dialog. `schedule-delete` carries the HEAD commit that the
 * dialog showed (`''` for an unborn HEAD), so the Worker removes the worktree
 * only while HEAD still points at it.
 */
export type LastTabCloseChoice
  = | { kind: 'cancel' }
    | { kind: 'close-anyway' }
    | { kind: 'schedule-delete', expectedHeadCommit: string, force: boolean, reviewedForceReasons: string[] }

export interface LastTabConfirmState extends InspectLastTabCloseResponse {
  keep?: (pin: boolean) => Promise<void>
  alreadyPinned?: boolean
  pinPending?: boolean
  retryBatchId?: string | undefined
  pinError?: string | undefined
  workerId: string
  tabId: string
  tabType: TabTypeT
  /**
   * What this close would interrupt, when the tab is also running work.
   *
   * This dialog supersedes the busy prompt -- one click must not answer two
   * dialogs -- so it has to carry the busy fact itself. Otherwise the one user
   * who most needs to hear that a process is still writing into the directory,
   * the one about to pick "Delete Worktree", is the one this path silences.
   */
  busyReason?: TabBusyReason | null
  resolve: (choice: LastTabCloseChoice) => void
}

export interface LastTabCloseDialogProps {
  state: LastTabConfirmState
  /** Called after resolve() to clear the dialog from the parent. */
  onDismiss: () => void
  /**
   * Notified after a successful PushBranch with the refreshed
   * inspectLastTabClose payload (diff/unpushed/can_push may have
   * changed). The parent owns `state` so it must merge the new fields
   * back into its LastTabConfirmState; the dialog renders directly off
   * `props.state` and updates re-render automatically.
   */
  onStatusRefreshed?: (status: InspectLastTabCloseResponse) => void
}

// Confirmation dialog rendered when closing the last tab for a worktree
// or for a branch with pending git state (dirty tree, unpushed commits).
// Offers Push / schedule-delete (worktree) / close-anyway alongside Cancel.
export const LastTabCloseDialog: Component<LastTabCloseDialogProps> = (props) => {
  // One id, shared by the visible reason and the button's description. See
  // the <Tooltip describedBy> prop for why the description must not be a
  // second copy of a sentence the dialog already shows.
  const blockedReasonId = `last-tab-blocked-reason-${createUniqueId()}`

  const isWorktree = () => props.state.target === LastTabCloseTarget.WORKTREE
  const [pushPending, setPushPending] = createSignal(false)
  const [pinChoice, setPinChoice] = createSignal<LastTabConfirmState['resolve']>()
  const pinChecked = () => pinChoice() === props.state.resolve || !!props.state.retryBatchId
  const pinBusy = () => !!props.state.pinPending || !!props.state.retryBatchId
  const pinFailed = () => !!props.state.pinError && !props.state.retryBatchId && !props.state.alreadyPinned
  const keepDisabled = () => pushPending() || !!props.state.pinPending

  // One predicate for the Delete button and for the notice that explains why it
  // is unavailable, THROUGH `isWorktree()` like every other site. Reading the
  // raw field at each site let the two disagree: the button is a WORKTREE-target
  // control, so a reason arriving on any other target rendered a warning with no
  // button beside it.
  const removalBlockedReason = createMemo(() =>
    isWorktree()
      ? worktreeRemovalBlockedReason(props.state.worktreeRemovalVerdict)
      : '',
  )

  const forceReasons = createMemo(() =>
    isWorktree() && !removalBlockedReason()
      ? worktreeRemovalForceReasons(props.state.worktreeRemovalVerdict)
      : [],
  )
  const requiresForce = () => forceReasons().length > 0
  const commitLoss = () => (requiresForce()
    ? worktreeRemovalCommitLoss(props.state.worktreeRemovalVerdict)
    : undefined)
  const forceConfirm = useForceDeleteConfirmation(() => props.state)

  // The directory the prompt is about. `worktreePath` carries it on the
  // worktree target; on the branch target the checkout IS the main repo, so
  // `repoRoot` is the same directory. `workingDir` is NOT interchangeable --
  // the worker resolves it per tab and it can sit in a subdirectory.
  const directory = () => (isWorktree()
    ? props.state.worktreePath
    : props.state.repoRoot)
  // The worker's home dir and path flavor, for the tilde path. The hook keys
  // its fetch to the ID rather than to the mount, which matters here: this
  // dialog renders under a non-keyed `<Show>`, so a second `open()` for another
  // worker re-points this same instance without remounting it.
  const homeDir = useWorkerHomeDir(() => props.state.workerId)
  const flavor = () => {
    const os = workerInfoStore.getOs(props.state.workerId)
    return os
      ? flavorFromOs(os)
      : undefined
  }

  const handleCancel = () => {
    if (pushPending())
      return
    props.state.resolve({ kind: 'cancel' })
    props.onDismiss()
  }

  // Failures here must not propagate: the push already succeeded, so a
  // rejection from inspectLastTabClose would surface a misleading
  // "Failed to push branch" toast (via PushBranchButton's useDialogSubmit
  // onError) and skip the success toast. Treat the refresh as best-effort.
  //
  // A degraded refresh (worktree vanished, git broke) returns a response
  // with shouldPrompt=false + errorHint instead of rejecting. The dialog
  // stays open so the user still sees the pre-push branch state, but the
  // dialog skipped the post-push safety check — surface the hint as a warn toast
  // so the user isn't silently left looking at stale state. Mirrors
  // useTabOperations.handleTabClose's error_hint handling.
  const refreshStatus = async () => {
    try {
      const updated = await workerGit.inspectLastTabClose(props.state.workerId, {
        tab: { tabType: props.state.tabType, tabId: props.state.tabId },
      })
      if (updated.errorHint) {
        showWarnToast(updated.errorHint)
      }
      props.onStatusRefreshed?.(updated)
    }
    catch (err) {
      log.warn('inspectLastTabClose after push failed', err)
    }
  }

  const handleScheduleDelete = () => {
    if (pushPending() || pinBusy() || removalBlockedReason() || (requiresForce() && !forceConfirm.confirmed()))
      return
    // The state follows every refreshed inspection (onStatusRefreshed), so the
    // pin is the commit of the response that the user saw last.
    props.state.resolve({
      kind: 'schedule-delete',
      expectedHeadCommit: props.state.headCommit,
      force: requiresForce(),
      reviewedForceReasons: [
        ...forceReasons(),
      ],
    })
    props.onDismiss()
  }
  const handleCloseAnyway = () => {
    if (pushPending() || props.state.pinPending)
      return
    if (props.state.keep) {
      void props.state.keep(pinChecked())
      return
    }
    props.state.resolve({ kind: 'close-anyway' })
    props.onDismiss()
  }

  return (
    <Dialog title="Close Last Tab" class={keepStyles.dialog} onClose={handleCancel} busy={pushPending()}>
      <section class={keepStyles.dialogBody}>
        {/* The lead sentence states WHICH KIND of checkout this is about and
            nothing else. The rows below name it and give its directory, so an
            inline path here only printed the same string twice -- raw both
            times, because a sentence has no room to tilde-compress it. */}
        <p>
          <Show
            when={isWorktree()}
            fallback="This closes the last non-worktree tab for this branch."
          >
            This closes the last tab for this worktree.
          </Show>
        </p>
        <BranchStatusInfo
          uninspectedWorkingTree={contentForceReasons(forceReasons(), commitLoss()).length > 0 || Boolean(props.state.errorHint)}
          commitLoss={commitLoss()}
          branch={{
            isWorktree: isWorktree(),
            branchName: props.state.branchName,
            directory: directory(),
            homeDir: homeDir(),
            ...(flavorProps(flavor())),
            ...(props.state.gitState !== undefined
              ? { gitState: props.state.gitState }
              : {}),
          }}
          affectedTabs={{
            counts: { [props.state.tabType]: 1 },
            // AGENT / TERMINAL closes stop a running process; a FILE, IMAGE
            // or BROWSER close stops none. The dialog uses willStop
            // to pick the verb ("will be stopped" vs. "will keep
            // running"), and a closed viewer tab is just gone — there's
            // no process to stop or keep — so the more accurate phrasing
            // is "will keep running" for the (zero) agents/terminals.
            willStop: !isPayloadBackedTabType(props.state.tabType),
          }}
        />
        {/* The running work this close would interrupt. BranchStatusInfo above
            counts the tab and says it "will be stopped"; it never names the
            turn, the background tasks or the processes. Same component the
            busy-only prompt uses, so both surfaces word the fact identically. */}
        <Show when={props.state.busyReason}>
          {reason => <TabBusyDetails reason={reason()} />}
        </Show>
        <Show when={isWorktree()}>
          <p data-testid="last-tab-delete-consequence">
            Delete Worktree removes this directory and its branch.
          </p>
        </Show>
        {/* Why the Delete button below is unavailable. The worker's removal
            preflight rides on the same inspect response that opened this
            dialog, so it states the refusal while the tab is still open.
            After the tab closes, the removal runs unattended and no
            surface is left to report a refusal. This renders the reason as
            visible text, not only in the button's tooltip, because a
            greyed-out destructive option with no stated reason looks like
            a defect. */}
        <Show when={removalBlockedReason()}>
          <div id={blockedReasonId} class={warningText} data-testid="last-tab-blocked-reason">
            {removalBlockedReason()}
          </div>
        </Show>
        <ForceDeleteWarning
          isWorktree
          reasons={forceReasons()}
          commitLoss={commitLoss()}
          checkbox={{
            id: forceConfirm.checkboxId,
            checked: forceConfirm.confirmed(),
            disabled: pushPending(),
            onChange: forceConfirm.setConfirmed,
          }}
        />
        {/* The worker sets error_hint when a probe it needed did not answer.
            An empty blocked reason is also what a clean worktree sends, so
            without this the user cannot tell a removal git accepts from one
            nobody checked. */}
        <Show when={props.state.errorHint}>
          <div class={warningText}>{props.state.errorHint}</div>
        </Show>
        <Show when={props.state.keep}>
          <div class={keepStyles.keepCard}>
            <p class={keepStyles.keepNote}>Close Anyway keeps the files on disk.</p>
            <Show
              when={!props.state.alreadyPinned}
              fallback={(
                <p class={keepStyles.pinnedStatus}>
                  <Icon icon={Pin} size="xs" />
                  Pinned in this workspace
                </p>
              )}
            >
              <label class={keepStyles.pinRow}>
                <input
                  class={keepStyles.pinCheckbox}
                  type="checkbox"
                  checked={pinChecked()}
                  disabled={pushPending() || pinBusy()}
                  onChange={e => setPinChoice(() => e.currentTarget.checked ? props.state.resolve : undefined)}
                />
                Pin checkout in this workspace
              </label>
            </Show>
            <Show when={props.state.pinError}>{error => <p class={alertBanner} role="alert">{error()}</p>}</Show>
          </div>
        </Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class="outline" onClick={handleCancel} disabled={pushPending()}>
          Cancel
        </button>
        <Show when={hasPushableWork(props.state.gitState)}>
          {/* `workingDir` is the dir the worker itself resolved for this tab
              and echoed back on the inspect response, so the push runs in
              exactly the repo this prompt is about. */}
          <PushBranchButton
            workerId={props.state.workerId}
            workingDir={props.state.workingDir}
            gitState={props.state.gitState}
            onPushed={refreshStatus}
            disabled={pinBusy()}
            onPendingChange={setPushPending}
          />
        </Show>
        <Show when={isWorktree()}>
          {/* Disabled when git refuses the removal. "Close Anyway" stays
              available, so the user still closes the tab -- only the
              removal is refused.

              The blocked reason goes to `blocked`, and never to a `title` or
              to an outer <Tooltip>: ConfirmButton owns its own tooltip, because
              its name is STATE that changes when the button arms, and one
              tooltip nested in another disables the outer one entirely. See
              that component's return for the mechanism.

              The same text also renders in the body above, for anybody who
              never hovers, and `reasonId` points the description at THAT
              element -- so the reason reaches the accessibility tree once
              rather than twice. */}
          <ConfirmButton
            data-variant="danger"
            disabled={pushPending() || pinBusy() || Boolean(removalBlockedReason()) || (requiresForce() && !forceConfirm.confirmed())}
            {...(requiresForce()
              ? { confirmLabel: 'Confirm Force Delete?' }
              : {})}
            {...(removalBlockedReason() !== ''
              ? {
                  blocked: {
                    reason: removalBlockedReason(),
                    reasonId: blockedReasonId,
                  },
                }
              : {})}
            onClick={handleScheduleDelete}
          >
            {requiresForce()
              ? 'Force Delete Worktree'
              : 'Delete Worktree'}
          </ConfirmButton>
        </Show>
        <Show
          when={pinFailed()}
          fallback={(
            <ConfirmButton class="outline" onClick={handleCloseAnyway} disabled={keepDisabled()}>
              {props.state.retryBatchId ? 'Retry Pin Change' : 'Close Anyway'}
            </ConfirmButton>
          )}
        >
          <ConfirmButton class="outline" onClick={() => void props.state.keep?.(true)} disabled={keepDisabled()}>
            Retry
          </ConfirmButton>
          <ConfirmButton class="outline" onClick={() => void props.state.keep?.(false)} disabled={keepDisabled()}>
            Close Without Pinning
          </ConfirmButton>
        </Show>
      </footer>
    </Dialog>
  )
}
