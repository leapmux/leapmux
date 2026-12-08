import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { CrdtOp } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { CloseTabResponse } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { OpBuilderCtx } from '~/lib/crdt/bridge'
import type { TabCloseTopology } from '~/lib/crdt/tabHierarchy'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabView } from '~/stores/tabView'
import { create, toJsonString } from '@bufbuild/protobuf'
import { userCRDTClient } from '~/api/clients'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { BatchRejectionReason, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { guardedTabCloseBatch, planTabClose, tabWorkspaces } from '~/lib/crdt/tabHierarchy'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { removeEmptyFloatingWindow } from './tileLifecycle'
import { rejectionLabel } from './useOpsSubmitter'

export interface StructuralClosePlan {
  target: { case: 'nodeId' | 'floatingWindowId', value: string }
  ops: CrdtOp[]
  onCommitted?: (() => void) | undefined
}

export interface StructuralClose {
  workspaceId: string
  build: (context: OpBuilderCtx, state: UserCrdtState) => StructuralClosePlan | undefined
  onMove?: (() => void) | undefined
}

export interface WorktreeTabReview {
  topology: TabCloseTopology
  tabs: Tab[]
  directTabIds: readonly string[]
}

export type ActiveCloseTree
  = | {
    kind: 'close'
    review: CloseTabTreeReview
    confirm: (selected: ReadonlySet<string>) => Promise<string | undefined>
    push: (row: CloseCheckout, selected: TabCloseReviewedPush) => Promise<string>
    cancel: () => void
    move?: (() => void) | undefined
  }
  | {
    kind: 'lost-worker-recovery'
    tabs: readonly Tab[]
    hints: readonly string[]
    confirm: () => Promise<string | undefined>
    cancel: () => void
  }

/** A member on a tile that no live node chain places in an existing workspace. No review and no Worker teardown can reach it. */
export const unplacedGroupMemberMessage = 'One tab in this group has no workspace, so it cannot be reviewed. Nothing was closed.'
export const unplacedCheckoutTabMessage = 'One tab in this checkout has no workspace, so its tabs cannot be reviewed or closed.'

export function closeCheckoutFingerprint(row: CloseCheckout): string {
  const { review } = row
  const checkout = toJsonString(TabCloseCheckoutReviewSchema, {
    ...review,
    removalSelectionId: '',
    reviewedPush: undefined,
    reviewedPushUnavailableReason: '',
    tabs: [...review.tabs].sort((a, b) => a.tabId.localeCompare(b.tabId)),
  })
  return JSON.stringify([row.workerId, checkout])
}

export function sameCheckoutReview(previous: CloseTabTreeReview, next: CloseTabTreeReview): boolean {
  const fingerprint = (review: CloseTabTreeReview) => JSON.stringify([
    review.checkouts.map(closeCheckoutFingerprint).sort(),
    [...review.hints].sort(),
    review.busy.map(tab => JSON.stringify([tab.tab.id, tab.reason])).sort(),
  ])
  return fingerprint(previous) === fingerprint(next)
}

export function closeTopologyFingerprint(topology: TabCloseTopology): string {
  return JSON.stringify([
    topology.native.map(tab => [tab.tabId, tab.tileId?.value, tab.workerId?.value]).sort(),
    topology.plans.map(plan => toJsonString(TabClosePlanSchema, {
      ...plan,
      descendants: [...plan.descendants].sort((a, b) => (a.tab?.tabId ?? '').localeCompare(b.tab?.tabId ?? '')),
    })).sort(),
  ])
}

export function closeState(): UserCrdtState | null | undefined {
  const bridge = getCRDTBridge()
  return bridge?.confirmedState?.() ?? bridge?.speculativeState()
}

export async function refreshCloseState(workspaceIds: readonly string[]): Promise<UserCrdtState | undefined> {
  try {
    const currentUser = closeState()?.userId
    const { state } = await userCRDTClient.getMaterialized({
      workspaceIds: [...workspaceIds],
    })
    if (!state || state.userId !== currentUser || closeState()?.userId !== currentUser)
      return undefined
    const { userId, tabs, nodes, workspaces, floatingWindows } = state
    return create(UserCrdtStateSchema, {
      userId,
      tabs,
      nodes,
      workspaces,
      floatingWindows,
    })
  }
  catch {
    return undefined
  }
}

export function topologyTabs(view: TabView, topology: TabCloseTopology, state: UserCrdtState): Tab[] {
  const workspaceOf = tabWorkspaces(state)
  return [
    ...topology.ordinary,
    ...topology.native,
  ].flatMap((record) => {
    const type = record.tabType
    const tileId = record.tileId?.value
    const workspaceId = workspaceOf(tileId ?? '')
    if (!workspaceId || type === TabType.UNSPECIFIED)
      return []
    const shared = {
      id: record.tabId,
      workspaceId,
      tileId,
      workerId: record.workerId?.value,
      parentTabId: record.parentTabId?.value,
      nativeRootAgentId: record.nativeRootAgentId?.value,
    }
    const local = view.getById(type, record.tabId)
    if (local) {
      return [
        {
          ...local,
          ...shared,
        },
      ]
    }
    return [
      { ...shared, type },
    ]
  })
}

/** True when an ordinary member has no row. `topologyTabs` gives that record no review, but `guardedTabCloseBatch` still tombstones it. */
export function hasUnreviewableMember(topology: TabCloseTopology, tabs: readonly Tab[]): boolean {
  const tabIds = new Set(tabs.map(tab => tab.id))
  return topology.ordinary.some(record => !tabIds.has(record.tabId))
}

export function buildWorktreeTabReview(
  view: TabView,
  state: UserCrdtState,
  directTabIds: string[],
  silent = false,
): WorktreeTabReview | undefined {
  directTabIds.sort()
  const topology = planTabClose(state, directTabIds, true)
  const tabs = topologyTabs(view, topology, state)
  if (hasUnreviewableMember(topology, tabs)) {
    if (!silent)
      showWarnToast(unplacedCheckoutTabMessage)
    return undefined
  }
  return {
    topology,
    tabs,
    directTabIds,
  }
}

export async function inspectCheckoutSet(tabs: readonly Tab[], prepareCheckoutActions: boolean) {
  const byWorker = new Map<string, Tab[]>()
  const hints: string[] = []
  for (const tab of tabs) {
    // Non-Git viewer tabs (ARTIFACT, ARTIFACTS, IMAGE) never own a git worktree
    // or checkout reference; sending them to InspectTabsClose causes the Worker
    // to mark them unmatched and block worktree removal on a parent tab.
    if (tab.type === TabType.ARTIFACT || tab.type === TabType.ARTIFACTS || tab.type === TabType.IMAGE)
      continue
    if (!tab.workerId) {
      hints.push(`The Worker for ${tabDisplayLabel(tab)} could not be reached.`)
      continue
    }
    const members = byWorker.get(tab.workerId)
    if (members)
      members.push(tab)
    else
      byWorker.set(tab.workerId, [tab])
  }
  const results = await Promise.all([...byWorker].map(async ([workerId, members]) => {
    try {
      const reply = await workerGit.inspectTabsClose(workerId, {
        tabs: members.map(tab => ({ tabType: tab.type, tabId: tab.id })),
        prepareCheckoutActions,
      })
      for (const item of reply.items) {
        if (!item.errorHint)
          continue
        // The Worker copies the error of an unverified checkout onto each of
        // its tabs. The row shows that error beside the checkout choices, so
        // the item repeats it. An item error with no such row stands alone.
        const echoed = reply.checkouts.some(review =>
          review.disposition === TabCloseCheckoutDisposition.UNVERIFIED
          && review.errorHint === item.errorHint
          && review.tabs.some(tab => tab.tabType === item.tab?.tabType && tab.tabId === item.tab?.tabId))
        if (!echoed)
          hints.push(item.errorHint)
      }
      return reply.checkouts.map(review => ({ workerId, review }))
    }
    catch {
      hints.push(`The Worker could not inspect the checkouts for ${members.map(tabDisplayLabel).join(', ')}.`)
      return []
    }
  }))
  return {
    checkouts: results.flat(),
    hints: hints.sort(),
  }
}

export interface CommitTabTopologyDeps {
  view: TabView
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore> | undefined
  retireAgentTabLocally: (agentId: string) => void
  ownerWorkspaceFor: (tab: Tab) => string | null
  migrateFocusAfterTabClose: (sourceTileId: string | undefined) => void
  closeTabWithAction: (tab: Tab, worktreeAction: WorktreeAction, layoutCommitted?: boolean) => Promise<CloseTabResponse | undefined>
}

export async function commitTabTopology(
  deps: CommitTabTopologyDeps,
  topology: TabCloseTopology,
  tabs: readonly Tab[],
  structure?: StructuralClosePlan,
  action: WorktreeAction = WorktreeAction.KEEP,
) {
  const bridge = getCRDTBridge()
  if (!bridge?.commit)
    return { status: 'unavailable' as const, error: 'The workspace is not ready to close these tabs.' }
  const batch = guardedTabCloseBatch(ctxFromBridge(bridge), topology, structure?.ops ?? [], structure
    ? [
        {
          target: structure.target,
          physicalTabs: structure.ops.flatMap(op => op.body.case === 'tombstoneTab' && op.body.value.tab
            ? [op.body.value.tab]
            : []),
        },
      ]
    : [])
  if (!batch.ops.length) {
    return {
      status: 'committed' as const,
      results: new Map<string, Promise<CloseTabResponse | undefined>>(),
      isCurrent: () => getCRDTBridge() === bridge,
    }
  }
  const topologyAccount = closeState()?.userId
  const response = await bridge.commit(batch)
  if (response.kind !== 'committed') {
    const stale = response.kind === 'rejected' && (
      response.rejection.reason === BatchRejectionReason.BATCH_REJECTION_TAB_SUBTREE_CHANGED
      || response.rejection.reason === BatchRejectionReason.BATCH_REJECTION_TOMBSTONED_TARGET
    )
    return {
      status: stale ? 'stale' as const : response.kind,
      error: response.kind === 'rejected'
        ? `The Hub refused to close these tabs. ${rejectionLabel(response.rejection.reason)}`
        : 'The Hub could not confirm this close. Check the current workspace tabs.',
    }
  }
  if (getCRDTBridge() !== bridge || closeState()?.userId !== topologyAccount)
    return { status: 'unknown' as const, error: 'The account changed before the close result arrived.' }
  structure?.onCommitted?.()
  const ordinary = new Set(topology.ordinary.map(tab => tab.tabId))
  const results = new Map(tabs.map(tab => [
    tab.id,
    (async () => {
      if (!ordinary.has(tab.id)) {
        if (tab.type === TabType.AGENT) {
          deps.retireAgentTabLocally(tab.id)
          if (!deps.ownerWorkspaceFor(tab))
            deps.migrateFocusAfterTabClose(tab.tileId)
          removeEmptyFloatingWindow(deps.layoutStore, deps.floatingWindowStore, deps.view, tab.tileId, tab.workspaceId)
        }
        return undefined
      }
      try {
        return await deps.closeTabWithAction(tab, action, true)
      }
      catch (error) {
        showWarnToast(`Closed ${tabDisplayLabel(tab)}, but cleanup could not finish.`, error)
        return undefined
      }
    })(),
  ] as const))
  return {
    status: 'committed' as const,
    results,
    isCurrent: () => getCRDTBridge() === bridge && closeState()?.userId === topologyAccount,
  }
}

export async function removeCheckout(workerId: string, path: string, removalSelectionId: string): Promise<void> {
  try {
    const result = await workerGit.removeGitWorktree(workerId, {
      path,
      removalSelectionId,
      force: false,
      deleteBranch: false,
    })
    if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.CONFIRMED)
      showInfoToast(`Deleted worktree ${path}. The branch is available.`)
    else if (result.reviewedOutcome === ReviewedWorktreeRemovalOutcome.REFUSED)
      showWarnToast(`The Worker refused to remove ${path}. ${result.reviewedErrorHint}`.trim())
    else
      showWarnToast(`The Worker could not confirm removal of ${path}. ${result.reviewedErrorHint}`.trim())
    if (result.cleanupWarning)
      showWarnToast(result.cleanupWarning)
  }
  catch {
    showWarnToast(`The Worker could not confirm removal of ${path}.`)
  }
}

export async function removeReviewedWorktree(
  row: CloseCheckout,
  results: ReadonlyMap<string, Promise<CloseTabResponse | undefined>>,
  isCurrent: () => boolean,
): Promise<void> {
  const path = row.review.checkoutPath
  const dependencies = await Promise.all(row.review.tabs.map(tab => results.get(tab.tabId)))
  if (!isCurrent())
    return
  const failures = dependencies.map(reply => reply?.teardownState)
  if (!dependencies.length || failures.some(state => state !== TabTeardownState.CONFIRMED)) {
    const reason = failures.includes(TabTeardownState.FAILED)
      ? 'Worker cleanup failed.'
      : !dependencies.length || failures.some(state => state === undefined || state === TabTeardownState.UNSPECIFIED)
          ? 'Worker cleanup could not be confirmed.'
          : 'Worker cleanup is pending.'
    showWarnToast(`${path} was kept on disk. ${reason}`)
    return
  }
  await removeCheckout(row.workerId, path, row.review.removalSelectionId)
}
