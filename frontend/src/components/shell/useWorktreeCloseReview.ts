import type { CommitTabTopologyDeps, WorktreeTabReview } from './tabCloseTopology'
import type { Tab } from '~/stores/tab.types'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabCloseCheckoutDisposition } from '~/generated/proto/leapmux/v1/git_pb'
import { getLayoutBridge, ordinaryTabRecord, placedTileChecker } from '~/lib/layout'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { KEEP_WORKTREE, NO_WORKTREE_CHOICE } from './closeTabOnWorker'
import {
  buildWorktreeTabReview,
  closeState,
  closeTopologyFingerprint,
  commitTabTopology,
  inspectCheckoutSet,
  refreshCloseState,
  reportCloseRequest,
  startCheckoutRemoval,
} from './tabCloseTopology'

type RefreshWorktreeReview = (review: WorktreeTabReview) => void

export interface CloseReviewedWorktreeOptions {
  workerId: string
  path: string
  selectionId: string
  force?: boolean | undefined
  reviewed?: WorktreeTabReview | undefined
  onRefresh?: RefreshWorktreeReview | undefined
}

export function useWorktreeCloseReview(deps: CommitTabTopologyDeps) {
  const { view } = deps

  function captureWorktreeTabReview(seeds: readonly Tab[], state = closeState(), silent = false): WorktreeTabReview | undefined {
    if (!state)
      return undefined
    return buildWorktreeTabReview(view, state, seeds.map(tab => tab.id), silent)
  }

  async function readWorktreeReview(workerId: string, path: string): Promise<WorktreeTabReview | undefined> {
    const bridge = getLayoutBridge()
    const account = closeState()?.userId
    let liveTabs
    let blockedReason
    try {
      const response = await workerGit.inspectWorktreeRemoval(workerId, { path, includeLiveTabs: true })
      liveTabs = response.liveTabs
      blockedReason = response.blockedReason
    }
    catch {
      showWarnToast('The Worker could not check the tabs for this checkout.')
      return undefined
    }
    if (!bridge || getLayoutBridge() !== bridge || closeState()?.userId !== account)
      return undefined
    const fresh = await refreshCloseState()
    if (!fresh || getLayoutBridge() !== bridge || closeState()?.userId !== account) {
      showWarnToast('The Hub could not check the tabs for this checkout.')
      return undefined
    }
    const isPlaced = placedTileChecker(fresh)
    const directTabIds: string[] = []
    for (const tab of liveTabs) {
      const record = fresh.tabs[tab.tabId]
      if (!ordinaryTabRecord(record) || record.tabType !== tab.tabType || record.workerId !== workerId
        || !isPlaced(record.tileId)) {
        showWarnToast('The Hub could not match all Worker tabs for this checkout.')
        return undefined
      }
      directTabIds.push(record.tabId)
    }
    const review = buildWorktreeTabReview(view, fresh, directTabIds)
    return review && { ...review, blockedReason }
  }

  async function refreshWorktreeReview(workerId: string, path: string, onRefresh?: RefreshWorktreeReview, previous?: WorktreeTabReview) {
    const replacement = await readWorktreeReview(workerId, path) ?? previous
    if (replacement)
      onRefresh?.(replacement)
  }

  async function checkedWorktreeReview(workerId: string, path: string, reviewed: WorktreeTabReview | undefined, onRefresh?: RefreshWorktreeReview) {
    if (!reviewed) {
      showWarnToast('The tabs for this checkout were not reviewed. Open this dialog again to review them.')
      return undefined
    }
    const current = await readWorktreeReview(workerId, path)
    if (!current)
      return undefined
    if (closeTopologyFingerprint(reviewed.topology) !== closeTopologyFingerprint(current.topology)
      || !shallowEqualArrays(reviewed.directTabIds, current.directTabIds)) {
      onRefresh?.(current)
      showWarnToast('The tabs affected by this checkout changed. Confirm the new review.')
      return undefined
    }
    return current
  }

  const closeWorktreeTabsKeeping = async (workerId: string, path: string, reviewed?: WorktreeTabReview, onRefresh?: RefreshWorktreeReview): Promise<boolean> => {
    const plan = await checkedWorktreeReview(workerId, path, reviewed, onRefresh)
    if (!plan)
      return false
    // The answer is about this checkout. A child tab that closes with them can stand in another one.
    const inCheckout = new Set(plan.directTabIds)
    const outcome = await commitTabTopology(deps, plan.topology, plan.tabs, undefined, tabId => inCheckout.has(tabId)
      ? KEEP_WORKTREE
      : NO_WORKTREE_CHOICE)
    if (outcome.status === 'committed') {
      showInfoToast('Tabs closed. Worktree kept on disk.')
      return true
    }
    if (outcome.status === 'stale')
      await refreshWorktreeReview(workerId, path, onRefresh)
    else if (outcome.error)
      showWarnToast(outcome.error)
    return false
  }

  const closeReviewedWorktree = async ({ workerId, path, selectionId, force = false, reviewed, onRefresh }: CloseReviewedWorktreeOptions): Promise<boolean> => {
    const bridge = getLayoutBridge()
    const account = closeState()?.userId
    const plan = await checkedWorktreeReview(workerId, path, reviewed, onRefresh)
    if (!plan)
      return false
    const ordinaryIds = new Set(plan.topology.ordinary.map(tab => tab.tabId))
    if (plan.blockedReason) {
      onRefresh?.(plan)
      showWarnToast(plan.blockedReason)
      return false
    }
    const checkoutSet = await inspectCheckoutSet(plan.tabs.filter(tab => ordinaryIds.has(tab.id)), 'confirm')
    const checkout = checkoutSet.checkouts.find(row => row.workerId === workerId && row.review.checkoutPath === path)
    if (checkout?.review.disposition === TabCloseCheckoutDisposition.STILL_IN_USE) {
      await refreshWorktreeReview(workerId, path, onRefresh)
      showWarnToast('The tabs affected by this checkout changed. Confirm the new review.')
      return false
    }
    if (checkout?.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED
      || (!checkout && plan.directTabIds.length > 0)) {
      showWarnToast('The Worker could not confirm the checkout and all of its tabs.')
      return false
    }
    let blockedReason
    try {
      const proof = await workerGit.inspectWorktreeRemoval(workerId, { path, removalSelectionId: selectionId, force })
      blockedReason = proof.blockedReason
    }
    catch {
      showWarnToast('The Worker could not verify the reviewed checkout.')
      return false
    }
    if (blockedReason) {
      await refreshWorktreeReview(workerId, path, onRefresh, plan)
      showWarnToast(blockedReason)
      return false
    }
    if (getLayoutBridge() !== bridge || closeState()?.userId !== account)
      return false
    const removedTabIds = new Set((checkout?.review.tabs ?? []).map(t => t.tabId))
    const outcome = await commitTabTopology(deps, plan.topology, plan.tabs, undefined, undefined, {
      excludeTabIds: removedTabIds,
    })
    if (outcome.status === 'stale') {
      await refreshWorktreeReview(workerId, path, onRefresh)
      return false
    }
    if (outcome.status !== 'committed') {
      if (outcome.error)
        showWarnToast(outcome.error)
      return false
    }
    reportCloseRequest(outcome)
    // The Worker waits for the closing tabs, so the dialog closes once the
    // Hub committed the close, and the removal reports with its own toast.
    if (outcome.isCurrent()) {
      startCheckoutRemoval(workerId, path, selectionId, checkout
        ? [...checkout.review.tabs]
        : [], force, { ...outcome, onCheckoutRemoved: deps.onCheckoutRemoved })
    }
    return true
  }

  return {
    captureWorktreeTabReview,
    closeWorktreeTabsKeeping,
    closeReviewedWorktree,
  }
}
