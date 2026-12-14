import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WorktreeCloseChoice } from './closeTabOnWorker'
import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabIdentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import type { TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { CrdtOp } from '~/generated/proto/leapmux/v1/user_ops_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { OpBuilderCtx } from '~/lib/crdt/bridge'
import type { TabCloseTopology } from '~/lib/crdt/tabHierarchy'
import type { ClosedTabItem } from '~/stores/closedTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { create, toJsonString } from '@bufbuild/protobuf'
import { userCRDTClient } from '~/api/clients'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { BatchRejectionReason, TabClosePlanSchema } from '~/generated/proto/leapmux/v1/user_ops_pb'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { guardedTabCloseBatch, planTabClose, tabWorkspaces } from '~/lib/crdt/tabHierarchy'
import { closedTabItemFromTab, orderClosedTabsForRestore } from '~/stores/closedTabs.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { warnKeptBranch } from './closeResultToast'
import { KEEP_WORKTREE } from './closeTabOnWorker'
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
  blockedReason?: string | undefined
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

/**
 * Whether a tab type participates in Git worktree/checkout inspection and
 * live-process busy confirmation on close. Viewer-only tabs (`ARTIFACT`,
 * `ARTIFACTS`, `IMAGE`) never own a worktree or running process.
 */
export function tabParticipatesInCheckoutClose(type: TabType): boolean {
  return type !== TabType.ARTIFACT && type !== TabType.ARTIFACTS && type !== TabType.IMAGE
}

export async function inspectCheckoutSet(tabs: readonly Tab[], prepareCheckoutActions: boolean) {
  const byWorker = new Map<string, Tab[]>()
  const hints: string[] = []
  for (const tab of tabs) {
    // Non-Git viewer tabs never own a git worktree or checkout reference;
    // sending them to InspectTabsClose causes the Worker to mark them
    // unmatched and block worktree removal on a parent tab.
    if (!tabParticipatesInCheckoutClose(tab.type))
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
  onCheckoutRemoved?: ((workerId: string, path: string) => void) | undefined
  metadata?: Pick<TabMetadataStore, 'get'> | undefined
  onTabsClosed?: ((workspaceId: string, items: readonly ClosedTabItem[], opts: { showUndoToast: boolean }) => void) | undefined
  view: TabView
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore?: ReturnType<typeof createFloatingWindowStore> | undefined
  retireAgentTabLocally: (agentId: string) => void
  ownerWorkspaceFor: (tab: Tab) => string | null
  migrateFocusAfterTabClose: (sourceTileId: string | undefined) => void
  closeTabWithAction: (tab: Tab, worktree: WorktreeCloseChoice, layoutCommitted?: boolean) => Promise<TabCloseOutcome | undefined>
}

export interface CommitCloseHistory {
  excludeTabIds?: ReadonlySet<string> | undefined
  showUndoToast?: boolean | ((workspaceId: string) => boolean) | undefined
  isCurrent?: (() => boolean) | undefined
}

/**
 * Snapshot closing tabs grouped by workspace, ordered parent-before-child.
 * Call synchronously before close mutations retire metadata.
 */
function captureClosedTabsByWorkspace(
  tabs: readonly Tab[],
  metadata?: Pick<TabMetadataStore, 'get'>,
): Map<string, ClosedTabItem[]> {
  const tabsByWorkspace = new Map<string, Tab[]>()
  for (const tab of tabs) {
    if (!tab.workspaceId)
      continue
    const group = tabsByWorkspace.get(tab.workspaceId)
    if (group)
      group.push(tab)
    else
      tabsByWorkspace.set(tab.workspaceId, [tab])
  }
  const itemsByWorkspace = new Map<string, ClosedTabItem[]>()
  for (const [workspaceId, wsTabs] of tabsByWorkspace) {
    const ordered = orderClosedTabsForRestore(wsTabs)
    const items: ClosedTabItem[] = []
    for (const tab of ordered) {
      const item = closedTabItemFromTab(tab, metadata?.get(tab.id))
      if (item)
        items.push(item)
    }
    if (items.length > 0)
      itemsByWorkspace.set(workspaceId, items)
  }
  return itemsByWorkspace
}

function captureRecordableClosedTabs(
  topology: TabCloseTopology,
  tabs: readonly Tab[],
  worktree: WorktreeCloseChoice,
  excludeTabIds: ReadonlySet<string> | undefined,
  metadata?: Pick<TabMetadataStore, 'get'>,
): Map<string, ClosedTabItem[]> {
  const closedOrdinaryIds = new Set(topology.ordinary.map(tab => tab.tabId))
  const nativeRootByTabId = new Map(topology.native.map(tab => [tab.tabId, tab.nativeRootAgentId?.value]))
  const recordable = tabs.filter((tab) => {
    if (excludeTabIds?.has(tab.id))
      return false
    if (closedOrdinaryIds.has(tab.id))
      return worktree.action !== WorktreeAction.REMOVE
    const rootId = nativeRootByTabId.get(tab.id) ?? tab.nativeRootAgentId
    return Boolean(rootId) && !closedOrdinaryIds.has(rootId!)
  })
  return captureClosedTabsByWorkspace(recordable, metadata)
}

export async function commitTabTopology(
  deps: CommitTabTopologyDeps,
  topology: TabCloseTopology,
  tabs: readonly Tab[],
  structure?: StructuralClosePlan,
  worktree: WorktreeCloseChoice = KEEP_WORKTREE,
  history?: CommitCloseHistory,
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
  // The batch includes native descendants that can have no display row.
  const labels = new Map(tabs.map(tab => [
    tab.id,
    tabDisplayLabel(tab),
  ]))
  const closeTargets = batch.ops.flatMap(({ body }) => {
    if (body.case !== 'tombstoneTab' || !body.value.tab)
      return []
    const { tabId, tabType } = body.value.tab
    return [
      { tabId, tabType, label: labels.get(tabId) ?? '' },
    ]
  })
  if (!batch.ops.length) {
    return {
      status: 'committed' as const,
      closeTargets,
      results: new Map<string, Promise<TabCloseOutcome | undefined>>(),
      isCurrent: () => getCRDTBridge() === bridge,
    }
  }
  const topologyAccount = closeState()?.userId
  const closedByWorkspace = deps.onTabsClosed
    ? captureRecordableClosedTabs(topology, tabs, worktree, history?.excludeTabIds, deps.metadata)
    : undefined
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
        // No code awaits this promise for a tab that is not ordinary, so a
        // throw here must not become an unhandled rejection.
        try {
          if (tab.type === TabType.AGENT) {
            deps.retireAgentTabLocally(tab.id)
            if (!deps.ownerWorkspaceFor(tab))
              deps.migrateFocusAfterTabClose(tab.tileId)
            removeEmptyFloatingWindow(deps.layoutStore, deps.floatingWindowStore, deps.view, tab.tileId, tab.workspaceId)
          }
        }
        catch (error) {
          showWarnToast(`Closed ${tabDisplayLabel(tab)}, but cleanup could not finish.`, error)
        }
        return undefined
      }
      try {
        return await deps.closeTabWithAction(tab, worktree, true)
      }
      catch (error) {
        showWarnToast(`Closed ${tabDisplayLabel(tab)}, but cleanup could not finish.`, error)
        return undefined
      }
    })(),
  ] as const))
  const isCurrent = () => getCRDTBridge() === bridge && closeState()?.userId === topologyAccount
  if (closedByWorkspace && isCurrent() && (history?.isCurrent?.() ?? true)) {
    for (const [workspaceId, items] of closedByWorkspace) {
      const showUndoToast = typeof history?.showUndoToast === 'function'
        ? history.showUndoToast(workspaceId)
        : (history?.showUndoToast ?? false)
      deps.onTabsClosed?.(workspaceId, items, { showUndoToast })
    }
  }
  return {
    status: 'committed' as const,
    closeTargets,
    results,
    isCurrent,
  }
}

interface CloseReport {
  onCheckoutRemoved?: ((workerId: string, path: string) => void) | undefined
  closeTargets: readonly { tabType: TabType, tabId: string, label: string }[]
  isCurrent: () => boolean
}

export function reportCloseRequest(report: CloseReport) {
  const count = report.closeTargets.length
  if (count && report.isCurrent()) {
    showInfoToast(`The Hub confirmed a close request for ${count} ${count === 1
      ? 'tab'
      : 'tabs'}.`)
  }
}

/**
 * Starts the reviewed removal of a checkout right after the Hub committed the
 * close of its tabs, and returns at once. The Worker waits for each tab of
 * closingTabs to finish closing, then verifies the checkout and removes it with
 * its branch, so the browser waits for no close outcome.
 *
 * The call waits for the reply while the channel to the Worker stays
 * connected, because the Worker's wait has its own deadline. It never retries:
 * the Worker consumes the selection once. The detached promise never rejects:
 * every failure ends in a warning.
 */
export function startCheckoutRemoval(
  workerId: string,
  path: string,
  removalSelectionId: string,
  closingTabs: MessageInitShape<typeof TabIdentSchema>[],
  force: boolean,
  report: CloseReport,
): void {
  const targets = report.closeTargets.map(t => `${TabType[t.tabType]} ${t.tabId}${t.label
    ? ` (${t.label})`
    : ''}`)
  const prefix = targets.length
    ? `The Hub confirmed a close request for ${targets.join(', ')}. `
    : ''
  void (async () => {
    try {
      const result = await workerGit.removeReviewedWorktree(workerId, {
        path,
        removalSelectionId,
        closingTabs,
        force,
      }, { waitWhileConnected: true, retryUnavailable: false })
      if (!report.isCurrent())
        return
      if (result.outcome === ReviewedWorktreeRemovalOutcome.CONFIRMED) {
        report.onCheckoutRemoved?.(workerId, path)
        const cleanup = result.branchCleanup
        showInfoToast(cleanup && !cleanup.keptReason
          ? `Deleted worktree ${path} and branch ${cleanup.branchName}.`
          : `Deleted worktree ${path}.`)
        warnKeptBranch(cleanup)
      }
      else if (result.outcome === ReviewedWorktreeRemovalOutcome.REFUSED) {
        showWarnToast(`${prefix}The Worker refused to remove ${path}. ${result.errorHint}`.trim())
      }
      else {
        showWarnToast(`${prefix}The Worker could not confirm removal of ${path}. ${result.errorHint}`.trim())
      }
      if (result.cleanupWarning)
        showWarnToast(result.cleanupWarning)
    }
    catch {
      if (report.isCurrent())
        showWarnToast(`${prefix}The Worker could not confirm removal of ${path}.`)
    }
  })()
}
