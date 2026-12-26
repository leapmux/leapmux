import type { Component } from 'solid-js'
import type { BusyTab, TabActivityCheck } from '~/components/shell/tabBusyProbe'
import type { InspectBranchDeletionResponse } from '~/generated/proto/leapmux/v1/git_pb'
import type { Tab } from '~/stores/tab.types'
import { Code } from '@connectrpc/connect'
import { Pin } from 'lucide-solid'
import { createEffect, createMemo, createSignal, createUniqueId, For, on, Show } from 'solid-js'
import { workerGit } from '~/api/workerRpc'
import { Alert } from '~/components/common/Alert'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { labelRow } from '~/components/common/Dialog.css'
import { Spinner } from '~/components/common/Spinner'
import { showWarnToast } from '~/components/common/Toast'
import { workingTreeDeleteLabel } from '~/components/common/WorkingTree'
import { pinnedAlert, pinnedAlertBody, pinnedAlertIcon } from '~/components/shell/CloseTabTreeDialog.css'
import { showDeletionToast } from '~/components/shell/deletionToast'
import { TabBusyDetails } from '~/components/shell/TabBusyDetails'
import { busyGroupList } from '~/components/shell/TabBusyDetails.css'
import { statusBanner } from '~/components/shell/TabLauncher.css'
import { WorkerDialogShell } from '~/components/shell/WorkerDialogShell'
import { BranchSelect, createCheckoutSelection, partitionBranches, remoteCheckoutChoices } from '~/components/workspace/BranchSelect'
import { resolveStampedBranch } from '~/components/workspace/branchStamp'
import { BranchStatusInfo, countAffectedTabs, hasPushableWork } from '~/components/workspace/BranchStatusInfo'
import {
  contentForceReasons,
  ForceDeleteWarning,
  useForceDeleteConfirmation,
  worktreeRemovalBlockedReason,
  worktreeRemovalForceReasons,
} from '~/components/workspace/ForceDeleteWarning'
import { PushBranchButton } from '~/components/workspace/PushBranchButton'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GitCheckoutDiscovery } from '~/generated/proto/leapmux/v1/git_pb'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { useDeleteBranchInspect } from '~/hooks/useDeleteBranchInspect'
import { useDialogSubmit } from '~/hooks/useDialogSubmit'
import { useWorkerHomeDir } from '~/hooks/useWorkerHomeDir'
import { ChannelError } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { randomUUID } from '~/lib/idGenerator'
import { flavorFromOs } from '~/lib/paths'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText, warningText } from '~/styles/shared.css'

// Allow the Worker's two 30-second mutation steps and time for the reply.
// A lost reply must still release the dialog even if the channel stays open.
const BRANCH_DELETE_TIMEOUT_MS = 90_000

type ActivityCheck
  = | { status: 'checking' }
    | { status: 'ready', tabs: BusyTab[] }
    | { status: 'failed', tabs: BusyTab[], message: string }

interface DeleteBranchDialogProps {
  checkoutPinId?: string | undefined
  workerId: string
  /**
   * `git rev-parse --show-toplevel` of the branch group's working dir.
   * Same value as `Tab.gitToplevel`.
   */
  gitToplevel: string
  /**
   * True iff `gitToplevel` resolves to a linked worktree, as the row that
   * opened the dialog understands it. It SEEDS the title, the submit label and
   * the status rows so the first paint does not say "branch" about a worktree;
   * `inspectBranchDeletion` overrules it the moment it lands.
   */
  isWorktree: boolean
  /** Snapshot of tabs in the branch group at dialog-open time. */
  tabs: Tab[]
  liveTab?: (tab: Tab) => Tab | undefined
  checkoutForTab?: (tab: Tab) => string
  /** The reviewed tab subtrees that a worktree close will retire. */
  affectedTabs?: readonly Tab[] | undefined
  closeWorktreeTabsKeeping: () => Promise<boolean>
  closeReviewedWorktree: (options: { workerId: string, path: string, selectionId: string, force: boolean }) => Promise<boolean>

  /**
   * What closing this group would interrupt, per tab.
   *
   * This flow closes MANY tabs at once and deletes their working directory, and
   * it runs below `handleTabClose` -- so nothing else asks. BranchStatusInfo
   * counts the tabs and says they "will be stopped"; it never names the turn,
   * the background tasks or the processes. The single-tab and tile closes both
   * name them, and the last-tab dialog was given the same fact for the same
   * reason: the user about to delete a worktree is the one who most needs to
   * hear that a process is still writing into it.
   */
  checkActivity: (tabs: readonly Tab[]) => Promise<TabActivityCheck>

  /**
   * Reports the new local branch after an in-place deletion or a verified
   * change of checkout on failure. The shell updates the shared sidebar
   * label and refreshes Git status. Worktree removal closes the tabs instead.
   */
  onBranchChanged?: (newBranch: string) => void
  onUncertainDeletion: (operationId: string) => void
  onClose: () => void
}

export const DeleteBranchDialog: Component<DeleteBranchDialogProps> = (props) => {
  // The dialog is locked to (props.workerId, props.gitToplevel) — no
  // worker selector, no directory picker, no git-mode state. Both delete
  // paths (see handleWorktreeDelete vs handleBranchDelete) drive `run`.
  // Each one holds the dialog open under the busy overlay for as long as
  // it can still act on what it learns:
  //
  //   - the worktree path holds for the whole reviewed close. The
  //     coordinator proves the selection, commits the tab closes, waits
  //     for the Worker cleanup, and removes the checkout. A refusal keeps
  //     the dialog open.
  //   - the branch path reads the checkout from a partial result. A lost
  //     reply also starts recovery in the shell, which outlives this dialog.
  //
  // `error`/`setError` also back the inspect RPC's error sink (see
  // useDeleteBranchInspect's onError below), which runs while open.
  const { submitting, pending, error, setError, run } = useDialogSubmit({ fallback: 'Delete failed' })
  const [branchReviewExpired, setBranchReviewExpired] = createSignal(false)
  const [pushPending, setPushPending] = createSignal(false)
  const operationPending = () => pending() || pushPending()

  // The Worker discovers the checkout once and returns the snapshot and
  // branch list together. Push refreshes that review through the same RPC.
  /* oxlint-disable solid/reactivity -- dialog is locked to (workerId, gitToplevel) for its lifetime */
  const inspect = useDeleteBranchInspect({
    checkoutPinId: props.checkoutPinId,
    workerId: props.workerId,
    gitToplevel: props.gitToplevel,
    onError: (err) => {
      // A failed refresh leaves the old review for display only.
      setBranchReviewExpired(true)
      setError(formatErrorMessage(err, 'Failed to inspect branch'))
    },
  })
  /* oxlint-enable solid/reactivity */
  const info = inspect.info

  // Reads the state of the reviewed checkout again. When the inspection fails,
  // or when the checkout is a different one, it sets the error and expires the
  // review.
  const refreshReview = async () => {
    const previous = info()
    await inspect.refresh()
    const current = info()
    if (previous && current && (previous.branchName !== current.branchName
      || previous.isWorktree !== current.isWorktree || previous.worktreePath !== current.worktreePath)) {
      setBranchReviewExpired(true)
      setError('The checkout changed. Close and reopen the dialog to review it before deleting.')
    }
  }

  // The worktree disposition the whole dialog reads. The inspect response is
  // authoritative once it lands; until then the row's seed answers, so the
  // title and the submit button never name the wrong kind on the first paint.
  const isWorktree = () => info()?.isWorktree ?? props.isWorktree

  // The home dir and the path flavor behind the status block's tilde path. The
  // store is process-wide and usually already warm (the sidebar and the tile
  // renderer both read it), but a dialog opened before anything else touched
  // this worker would find it empty -- and `tildify` then shows the absolute
  // path, which is correct but long.
  const homeDir = useWorkerHomeDir(() => props.workerId)
  const flavor = () => {
    const os = workerInfoStore.getOs(props.workerId)
    return os
      ? flavorFromOs(os)
      : undefined
  }
  // Spread-ready `flavor` and `gitState`, each read ONCE: both answer
  // undefined until the worker does, and the spreads keep the props absent
  // then -- a second accessor call beside the first could not be narrowed.
  // `info()` is what the guarding `<Show>` reads, so inside it these read
  // the same snapshot the row renders.
  const flavorProps = () => {
    const value = flavor()
    return value !== undefined
      ? { flavor: value }
      : {}
  }
  const gitStateProps = () => {
    const value = info()?.gitState
    return value !== undefined
      ? { gitState: value }
      : {}
  }

  // Selectable branches exclude the one being deleted. The inspect RPC
  // returns the candidate list directly (only populated server-side when
  // !isWorktree), so the dialog renders the picker as soon as the
  // single inspect call lands — no second listGitBranches round trip.
  // Partition once into local/remote for BranchSelect; the picker reads
  // these arrays directly instead of re-walking the list every render.
  const branchPartition = createMemo(() => {
    const i = info()
    if (!i || i.isWorktree)
      return { local: [], remote: [], missing: false }
    const { local, remote } = partitionBranches(i.branches)
    const localNames = new Set(local.map(branch => branch.name))
    if (!localNames.has(i.branchName))
      return { local: [], remote: [], missing: true }
    return {
      missing: false,
      local: local.filter(branch => branch.name !== i.branchName),
      remote: remoteCheckoutChoices(remote, localNames),
    }
  })
  const switchSelection = createCheckoutSelection(branchPartition)

  // props.tabs is a snapshot frozen at dialog-open time per the
  // DeleteBranchDialogProps contract, so a one-shot read is correct.
  // oxlint-disable-next-line solid/reactivity
  const tabCounts = countAffectedTabs(props.affectedTabs ?? props.tabs)
  // A pinned path supplies no Push authority. Read the current owner at click time too.
  const pushWorkingDir = () => {
    for (const snapshot of props.tabs) {
      const tab = props.liveTab
        ? props.liveTab(snapshot)
        : snapshot
      if (!tab || tab.workerId !== props.workerId || tab.workspaceId !== snapshot.workspaceId || !tab.workingDir)
        continue
      const checkout = props.checkoutForTab
        ? props.checkoutForTab(tab)
        : tab.gitToplevel || tab.workingDir
      if (checkout === props.gitToplevel)
        return tab.workingDir
    }
    return ''
  }

  const branchBlockedReason = createMemo(() => {
    const i = info()
    if (!i || i.isWorktree)
      return ''
    const choices = branchPartition()
    if (choices.missing)
      return 'There is no local branch to delete. Create a commit first.'
    return choices.local.length === 0 && choices.remote.length === 0
      ? 'Cannot delete the only branch. Create another branch first.'
      : ''
  })

  // Why git refuses the worktree removal, from the OPEN-time inspect. The
  // Delete button reads it, so the user learns the refusal before arming a
  // destructive two-click confirm rather than after firing it. The worker
  // populates it only for a worktree, and this restates that gate so a reason
  // arriving on any other response cannot render a warning about a removal
  // this dialog never offers.
  // One id, shared by the visible reason and the button's description. See
  // the <Tooltip describedBy> prop for why the description must not be a
  // second copy of a sentence the dialog already shows.
  const blockedReasonId = `branch-delete-blocked-reason-${createUniqueId()}`

  const removalBlockedReason = createMemo(() => {
    const i = info()
    return i?.isWorktree
      ? worktreeRemovalBlockedReason(i.worktreeRemovalVerdict) || (!i.removalSelectionId
        ? 'The Worker could not prepare a deletion for this checkout.'
        : '')
      : ''
  })

  // The commits that the deletion loses, for a worktree and for a branch in
  // place. A deletion that the dialog refuses loses none.
  const commitLoss = () => (removalBlockedReason() || branchBlockedReason()
    ? undefined
    : info()?.commitLoss)
  const forceReasons = createMemo((): readonly string[] => {
    const i = info()
    if (i?.isWorktree) {
      return removalBlockedReason()
        ? []
        : worktreeRemovalForceReasons(i.worktreeRemovalVerdict)
    }
    // An in-place deletion keeps the working files, so it can lose only commits.
    const loss = commitLoss()
    return loss
      ? [loss.reason]
      : []
  })
  const requiresForce = () => forceReasons().length > 0
  const forceConfirm = useForceDeleteConfirmation(() => info())

  // Check activity only when the Worker confirms this action stops tabs.
  const [activityCheck, setActivityCheck] = createSignal<ActivityCheck>({ status: 'checking' })
  const reportActivityError = (err: unknown, tabs: BusyTab[]) => {
    const fallback = 'Could not check tab activity'
    setActivityCheck({ status: 'failed', tabs, message: formatErrorMessage(err, fallback) || fallback })
  }
  const activityFetch = createGuardedFetch<void, TabActivityCheck>({
    fetch: () => props.checkActivity(props.affectedTabs ?? props.tabs),
    applySuccess: ({ busyTabs: tabs, errors }) => {
      if (errors.length > 0)
        reportActivityError(errors[0], tabs)
      else
        setActivityCheck({ status: 'ready', tabs })
    },
    onError: err => reportActivityError(err, []),
  })
  const checkTabActivity = () => {
    setActivityCheck({ status: 'checking' })
    void activityFetch.run()
  }
  createEffect(on(() => info()?.isWorktree === true, (worktree) => {
    if (worktree)
      checkTabActivity()
    else
      void activityFetch.run(null)
  }))
  const busyTabs = () => {
    const check = activityCheck()
    return info()?.isWorktree && check.status !== 'checking' && check.tabs.length > 0
      ? check.tabs
      : undefined
  }
  const activityError = () => {
    const check = activityCheck()
    return info()?.isWorktree && check.status === 'failed'
      ? check.message
      : undefined
  }
  const pinnedTabs = createMemo(() => (props.affectedTabs ?? props.tabs).filter(tab => tab.pinned))
  const hasPinnedWorktreeTabs = () => isWorktree() && pinnedTabs().length > 0
  const canCloseWorktreeTabs = () => activityCheck().status === 'ready' && !operationPending() && !hasPinnedWorktreeTabs()
  const statusMessage = () => {
    const snapshot = info()
    if (!snapshot && !error())
      return 'Inspecting branch state'
    if (snapshot?.isWorktree && activityCheck().status === 'checking')
      return 'Checking tab activity'
    return undefined
  }

  const canSubmit = () => {
    const i = info()
    if (!i || operationPending() || branchReviewExpired() || (requiresForce() && !forceConfirm.confirmed()))
      return false
    if (i.isWorktree)
      return canCloseWorktreeTabs() && !removalBlockedReason()
    return !branchBlockedReason() && switchSelection.value() !== ''
  }

  // The escape hatch for a refused or force-required removal, and the
  // counterpart of the last-tab dialog's "Close Anyway": the tabs are still
  // closable even if the user keeps the worktree on disk.
  const offersKeepingWorktree = () => isWorktree() && (Boolean(removalBlockedReason()) || requiresForce())
  const handleCloseTabsKeepingWorktree = () => {
    if (!canCloseWorktreeTabs() || !offersKeepingWorktree())
      return
    void run(async () => {
      if (await props.closeWorktreeTabsKeeping())
        props.onClose()
    })
  }

  const handleWorktreeDelete = (info: InspectBranchDeletionResponse) => {
    void run(async () => {
      if (!info.removalSelectionId) {
        setError('Review the checkout again before deleting it.')
        return
      }
      const path = info.worktreePath || props.gitToplevel
      if (await props.closeReviewedWorktree({
        workerId: props.workerId,
        path,
        selectionId: info.removalSelectionId,
        force: requiresForce(),
      })) {
        props.onClose()
      }
    })
  }

  // Reinspecting deletion would replace the original target with the new
  // checkout, so read only the actual attachment first. Inspect again only when
  // the checkout still holds the original branch, and the Worker refused
  // because the review is out of date: the branch moved, or another ref stopped
  // holding its commits.
  const reconcileFailedBranchDelete = async (original: string, failure: unknown) => {
    const refused = failure instanceof ChannelError && failure.source === 'rpc'
    const messages = [
      formatErrorMessage(failure, 'Delete failed'),
    ]
    let attached = ''
    try {
      const checkout = await workerGit.getGitInfo(props.workerId, { path: props.gitToplevel })
      if (checkout.checkoutDiscovery === GitCheckoutDiscovery.WORKTREE_FOUND && checkout.isRepoRoot)
        attached = checkout.attachedBranch
    }
    catch (err) {
      messages.push(formatErrorMessage(err, 'Failed to read Git information.'))
    }

    if (refused && attached && attached === original) {
      if (failure.code !== Code.FailedPrecondition) {
        setError(messages.join(' '))
        return
      }
      await refreshReview()
      if (!branchReviewExpired())
        setError('The review is out of date, so nothing was deleted. Review the current state of the branch, then delete it again.')
      return
    }

    setBranchReviewExpired(true)
    if (!attached) {
      messages.push('Could not confirm the current checkout.')
    }
    else if (attached !== original) {
      try {
        props.onBranchChanged?.(attached)
      }
      catch (err) {
        messages.push('Could not update the sidebar.', formatErrorMessage(err))
      }
    }

    // A snapshot cannot establish completion after a timeout or disconnect.
    messages.push(refused
      ? 'Close and reopen the dialog to review the current checkout.'
      : 'The Worker may still complete the deletion. Verify the result before trying another deletion.')
    setError(messages.join(' '))
  }

  // In-place deletion keeps the tabs running on the switched checkout.
  const handleBranchDelete = (i: InspectBranchDeletionResponse) => {
    const target = switchSelection.ref()
    if (!target)
      return
    void run(async () => {
      const operationId = randomUUID()
      let result
      try {
        result = await workerGit.deleteBranch(props.workerId, {
          operationId,
          ...(props.checkoutPinId
            ? { checkoutPinId: props.checkoutPinId }
            : {}),
          path: props.gitToplevel,
          branchToDelete: i.branchName,
          reviewedTip: i.reviewedTip,
          switchToBranch: target,
          ...(requiresForce()
            ? { force: true }
            : {}),
        }, { timeoutMs: BRANCH_DELETE_TIMEOUT_MS, retryUnavailable: false })
      }
      catch (err) {
        await reconcileFailedBranchDelete(i.branchName, err)
        if (!(err instanceof ChannelError && err.source === 'rpc'))
          props.onUncertainDeletion(operationId)
        return
      }
      if (result.deletionError) {
        setBranchReviewExpired(true)
        const messages = [result.deletionError]
        if (result.checkedOutBranch) {
          try {
            props.onBranchChanged?.(result.checkedOutBranch)
          }
          catch (err) {
            messages.push('Could not update the sidebar.', formatErrorMessage(err))
          }
        }
        else {
          messages.push('Could not confirm the current checkout.')
        }
        messages.push('Close and reopen the dialog to review the current checkout.')
        setError(messages.join(' '))
        return
      }
      // The delete succeeded on the worker. Surface success first, so the
      // user sees it even if the stamp below warns.
      showDeletionToast('Branch deleted', { holder: 'branch', id: result.deletedCommit })
      // Keep a sidebar failure separate from mutation success. Close last
      // because closing disposes the dialog and its access to the review.
      try {
        props.onBranchChanged?.(result.checkedOutBranch || resolveStampedBranch(target))
      }
      catch (err) {
        showWarnToast('Branch deleted, but failed to update the sidebar label', err)
      }
      props.onClose()
    })
  }

  const handleDelete = () => {
    const i = info()
    if (!i || !canSubmit())
      return
    if (i.isWorktree)
      handleWorktreeDelete(i)
    else
      handleBranchDelete(i)
  }

  return (
    <WorkerDialogShell
      title={isWorktree()
        ? 'Delete Worktree'
        : 'Delete Branch'}
      // Keep the modal open through deletion or Push and its refresh.
      submitting={operationPending()}
      error={error()}
      onClose={props.onClose}
      compact
      footer={(
        <>
          {/* `disabled` while submitting, to match DialogFormFooter's own
              Cancel. The Dialog `busy` flag covers only Escape, the backdrop
              click, and the X button; it never reaches a custom footer
              button, which calls `props.onClose()` directly. Without this
              gate the user can dismiss the dialog while DeleteBranch is in
              flight, and a failure then has nowhere to render. */}
          <button type="button" class="outline" disabled={operationPending()} onClick={() => props.onClose()}>
            Cancel
          </button>
          <Show when={hasPushableWork(info()?.gitState) && pushWorkingDir()}>
            <PushBranchButton
              workerId={props.workerId}
              workingDir={pushWorkingDir}
              gitState={info()?.gitState}
              onPushed={refreshReview}
              onPendingChange={setPushPending}
              disabled={pending() || branchReviewExpired() || !pushWorkingDir()}
            />
          </Show>
          <Show when={offersKeepingWorktree() && props.tabs.length > 0}>
            <ConfirmButton
              class="outline"
              disabled={!canCloseWorktreeTabs()}
              onClick={handleCloseTabsKeepingWorktree}
            >
              Close Tabs, Keep Worktree
            </ConfirmButton>
          </Show>
          {/* The spinner-in-submit pattern of DialogFormFooter, which this
              custom footer cannot use. The label states what is in flight.
              The worktree path proves the reviewed checkout, closes its
              tabs, and removes the checkout. The branch path switches the
              working directory and deletes the branch.

              The blocked reason goes to `blocked`, and never to a `title` or to
              an outer <Tooltip>: ConfirmButton owns its own tooltip, because its
              name is STATE that changes when the button arms, and one tooltip
              nested in another disables the outer one entirely. See that
              component's return for the mechanism. The same text also renders
              in the body above, for anybody who never hovers, and `reasonId`
              points the description at THAT element. */}
          <ConfirmButton
            data-variant="danger"
            disabled={!canSubmit()}
            {...(requiresForce()
              ? { confirmLabel: 'Confirm Force Delete?' }
              : {})}
            {...(removalBlockedReason()
              ? {
                  blocked: {
                    reason: removalBlockedReason(),
                    reasonId: blockedReasonId,
                  },
                }
              : {})}
            onClick={handleDelete}
          >
            <Show
              when={submitting.loading()}
              fallback={requiresForce()
                ? isWorktree()
                  ? 'Force Delete Worktree'
                  : 'Force Delete Branch'
                : workingTreeDeleteLabel(isWorktree())}
            >
              <Spinner />
              Deleting…
            </Show>
          </ConfirmButton>
        </>
      )}
    >
      <Show when={info()}>
        {i => (
          <>
            <Show when={hasPinnedWorktreeTabs()}>
              <Alert variant="warning" class={pinnedAlert} data-testid="branch-delete-pinned-alert">
                <span class={pinnedAlertBody}>
                  <Pin size={14} class={pinnedAlertIcon} aria-hidden="true" />
                  <span>
                    {pinnedTabs().length === 1
                      ? '1 pinned tab on this worktree cannot be closed. Unpin it before closing tabs or deleting the worktree.'
                      : `${pinnedTabs().length} pinned tabs on this worktree cannot be closed. Unpin them before closing tabs or deleting the worktree.`}
                  </span>
                </span>
              </Alert>
            </Show>
            {/* `isWorktree()` throughout, not `i().isWorktree`. Inside this
                `Show` the two are equal, so the difference is invisible today
                -- and that is the hazard: a block moved out from under the
                guard would silently drop the seed and paint the wrong kind
                until the RPC lands. One accessor answers everywhere. */}
            <BranchStatusInfo
              uninspectedWorkingTree={contentForceReasons(forceReasons(), commitLoss()).length > 0 || Boolean(i().errorHint)}
              commitLoss={commitLoss()}
              branch={{
                isWorktree: isWorktree(),
                branchName: i().branchName,
                // The worktree dir for a worktree, and the repo root this
                // dialog is locked to otherwise. `worktreePath` is populated
                // only on the worktree path, so it cannot serve both.
                directory: isWorktree()
                  ? i().worktreePath
                  : props.gitToplevel,
                ...(homeDir() !== undefined
                  ? {
                      homeDir: homeDir(),
                    }
                  : {}),
                ...flavorProps(),
                ...gitStateProps(),
              }}
              affectedTabs={{
                counts: isWorktree()
                  ? tabCounts
                  : branchBlockedReason()
                    ? {}
                    : {
                        [TabType.AGENT]: tabCounts[TabType.AGENT] ?? 0,
                        [TabType.TERMINAL]: tabCounts[TabType.TERMINAL] ?? 0,
                      },
                willStop: isWorktree(),
              }}
            />
            {/* The running work this close would interrupt, named the way every
                other close surface names it. */}
            <Show when={busyTabs()}>
              {tabs => (
                <div class={busyGroupList} data-testid="branch-delete-busy">
                  <For each={tabs()}>
                    {busy => (
                      <div>
                        <strong>{busy.title}</strong>
                        <TabBusyDetails reason={busy.reason} />
                      </div>
                    )}
                  </For>
                </div>
              )}
            </Show>
            {/* What Delete actually does, which is the one fact that separates
                the two paths and the one the old copy never stated: a worktree
                delete destroys a directory, a branch delete moves this one to
                another branch. The "only branch" case offers no delete at all,
                so it states nothing here and lets the error below speak. */}
            <Show when={!branchBlockedReason()}>
              <div data-testid="branch-delete-consequence">
                <Show
                  when={isWorktree()}
                  fallback="Deleting removes the branch. This working directory switches to the branch you pick below."
                >
                  Deleting removes this worktree directory and its branch.
                </Show>
              </div>
            </Show>
            {/* Why the Delete button is unavailable. Visible text, not the
                button's tooltip alone, because a greyed-out destructive
                option with no stated reason looks like a defect.
                The tooltip points aria-describedby at this visible reason
                so screen readers have one description. */}
            <Show when={removalBlockedReason()}>
              <div id={blockedReasonId} class={warningText} data-testid="branch-delete-blocked-reason">
                {removalBlockedReason()}
              </div>
            </Show>
            <ForceDeleteWarning
              isWorktree={isWorktree()}
              reasons={forceReasons()}
              commitLoss={commitLoss()}
              checkbox={{
                id: forceConfirm.checkboxId,
                checked: forceConfirm.confirmed(),
                disabled: operationPending(),
                onChange: forceConfirm.setConfirmed,
              }}
            />
            <Show when={i().errorHint}>
              {hint => (
                <div class={warningText} data-testid="branch-delete-error-hint">
                  {hint()}
                </div>
              )}
            </Show>
            <Show when={hasPushableWork(i().gitState) && !pushWorkingDir()}>
              <p class={statusBanner}>
                Open a tab in this checkout to push changes.
              </p>
            </Show>
            {/* A push-then-refresh keeps `info()` non-null but kicks the
                inspect RPC again. Without this indicator the dialog
                would render the stale pre-push state until the refresh
                lands, which contradicts the BranchStatusInfo counts the
                user just acted on. */}
            <Show when={inspect.loading()}>
              <div class={labelRow} data-testid="delete-branch-refresh-indicator">
                <Spinner />
                Refreshing branch state
              </div>
            </Show>
            <Show when={!isWorktree()}>
              <Show
                when={!branchBlockedReason()}
                fallback={(
                  <div class={errorText}>
                    {branchBlockedReason()}
                  </div>
                )}
              >
                <div>
                  <div class={labelRow}>Switch this working directory to:</div>
                  <BranchSelect
                    value={switchSelection.value()}
                    onChange={switchSelection.select}
                    disabled={operationPending() || branchReviewExpired()}
                    local={branchPartition().local}
                    remote={branchPartition().remote}
                  />
                </div>
              </Show>
            </Show>
          </>
        )}
      </Show>
      <Show when={statusMessage()}>
        {message => (
          <div class={labelRow} role="status">
            <Spinner />
            {message()}
          </div>
        )}
      </Show>
      <Show when={activityError()}>
        {message => (
          <div>
            <div class={errorText} role="alert">{message()}</div>
            <button type="button" class="outline" disabled={operationPending()} onClick={checkTabActivity}>
              Retry Activity Check
            </button>
          </div>
        )}
      </Show>
    </WorkerDialogShell>
  )
}
