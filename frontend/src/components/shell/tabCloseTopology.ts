import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WorktreeCloseChoice } from './closeTabOnWorker'
import type { CloseCheckout, CloseTabTreeReview, PreparedPush } from './CloseTabTreeDialog'
import type { TabIdentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import type { TabCloseReviewedPush } from '~/generated/proto/leapmux/v1/git_pb'
import type { LayoutCommand, SetTabParentCommand } from '~/generated/proto/leapmux/v1/layout_pb'
import type { TabCloseOutcome } from '~/generated/proto/leapmux/v1/worker_tab_pb'
import type { LayoutState, LayoutTab, TabCloseTopology } from '~/lib/layout'
import type { ClosedTabItem } from '~/stores/closedTabs.store'
import type { createFloatingWindowStore } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { Tab } from '~/stores/tab.types'
import type { TabMetadataStore } from '~/stores/tabMetadata.store'
import type { TabView } from '~/stores/tabView'
import { toJsonString } from '@bufbuild/protobuf'
import { layoutClient } from '~/api/clients'
import { workerGit } from '~/api/workerRpc'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { TabType, WorktreeAction } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedWorktreeRemovalOutcome, TabCloseCheckoutDisposition, TabCloseCheckoutReviewSchema } from '~/generated/proto/leapmux/v1/git_pb'
import { LayoutCommandRejectionReason, TabCloseGuardSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import {
  buildCloseTabsCommand,
  getLayoutBridge,
  layoutStateFromSnapshot,
  planTabClose,
  tabWorkspaces,
} from '~/lib/layout'
import { closedTabItemFromTab, orderClosedTabsForRestore } from '~/stores/closedTabs.store'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import { deletedBranchCommit, warnKeptBranch } from './closeResultToast'
import { NO_WORKTREE_CHOICE } from './closeTabOnWorker'
import { showDeletionToast } from './deletionToast'
import { removeEmptyFloatingWindow } from './tileLifecycle'
import { rejectionLabel } from './useLayoutRuntime'

export interface StructuralClosePlan {
  physicalTabs: readonly { tabType: TabType, tabId: string }[]
  buildCommand: (topology: TabCloseTopology, reparents: readonly SetTabParentCommand[]) => LayoutCommand
  /** Only an empty leaf can disappear without a review of its contents. */
  projectedPromotions?: ReadonlyMap<string, string>
  onCommitted?: ((promotions?: Map<string, string>) => void) | undefined
  onMove?: (() => void) | undefined
  prepareClose?: (() => Promise<boolean>) | undefined
  deferDraftRelocation?: (() => (() => void) | undefined) | undefined
}

export interface StructuralClose {
  workspaceId: string
  build: (state: LayoutState) => StructuralClosePlan | undefined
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
    preparePush: (row: CloseCheckout) => Promise<PreparedPush>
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
    pushWorkingDir: '',
    pushUnavailableReason: '',
    tabs: [...review.tabs].sort((a, b) => a.tabId.localeCompare(b.tabId)),
  })
  return JSON.stringify([row.workerId, checkout])
}

const checkoutLocation = (row: CloseCheckout) => JSON.stringify([row.workerId, row.review.checkoutPath])

/**
 * Compares a review with the quick one that `inspectCheckoutSet` reads for
 * 'confirm'. It leaves out what only the walk through the files establishes:
 * - The removal verdict. InspectWorktreeRemoval proves each deletion.
 * - All but the identity of a checkout that the review showed as unverified.
 *   The walk can be the reason, and the user confirmed a close without the
 *   Git state.
 */
export function sameCheckoutReview(previous: CloseTabTreeReview, next: CloseTabTreeReview): boolean {
  const unverified = new Set(previous.checkouts
    .filter(row => row.review.disposition === TabCloseCheckoutDisposition.UNVERIFIED)
    .map(checkoutLocation))
  const checkoutFingerprint = (row: CloseCheckout) => {
    const { target, branchName, headSha } = row.review
    return unverified.has(checkoutLocation(row))
      ? JSON.stringify([checkoutLocation(row), target, branchName, headSha])
      : closeCheckoutFingerprint({ ...row, review: { ...row.review, worktreeRemovalVerdict: undefined } })
  }
  const fingerprint = (review: CloseTabTreeReview) => JSON.stringify([
    review.checkouts.map(checkoutFingerprint).sort(),
    [...review.hints].sort(),
    review.busy.map(tab => JSON.stringify([tab.tab.id, tab.reason])).sort(),
  ])
  return fingerprint(previous) === fingerprint(next)
}

/**
 * Identifies the tabs that a review covers. It leaves out `pinned`: the dialog
 * shows the present pin of each tab, and an unpin changes nothing that the user
 * confirmed.
 */
export function closeTopologyFingerprint(topology: TabCloseTopology): string {
  return JSON.stringify([
    topology.native.map(tab => JSON.stringify([tab.tabId, tab.tileId, tab.workerId])).sort(),
    topology.guards.map(guard => toJsonString(TabCloseGuardSchema, guard)).sort(),
  ])
}

/**
 * The state that a close plans from. It includes the commands that the Hub did
 * not confirm yet, because the Hub runs them before the close.
 */
export function closeState(): LayoutState | null | undefined {
  return getLayoutBridge()?.speculativeState()
}

/**
 * Reads the present state from the Hub after a rejected close. It reads every
 * workspace, because a native view can be in a different workspace from its root.
 */
export async function refreshCloseState(): Promise<LayoutState | undefined> {
  try {
    const currentUser = closeState()?.userId
    const { snapshot } = await layoutClient.getLayoutSnapshot({ workspaceIds: [] })
    if (!snapshot || snapshot.userId !== currentUser || closeState()?.userId !== currentUser)
      return undefined
    return layoutStateFromSnapshot(snapshot)
  }
  catch {
    return undefined
  }
}

/**
 * Refuses a close that `blockers` blocks, and tells the user what to unpin.
 * Returns whether it refused.
 */
export function refusePinnedClose(tabId: string, blockers: readonly LayoutTab[]): boolean {
  if (blockers.length === 0)
    return false
  showWarnToast(blockers.some(blocker => blocker.tabId === tabId)
    ? 'Unpin this tab before closing it.'
    : 'Unpin pinned child tabs before closing this tab.')
  return true
}

export function topologyTabs(view: TabView, topology: TabCloseTopology, state: LayoutState): Tab[] {
  const workspaceOf = tabWorkspaces(state)
  return [
    ...topology.ordinary,
    ...topology.native,
  ].flatMap((record) => {
    const type = record.tabType
    const tileId = record.tileId
    const workspaceId = workspaceOf(tileId)
    if (!workspaceId || type === TabType.UNSPECIFIED)
      return []
    const shared = {
      id: record.tabId,
      workspaceId,
      tileId,
      pinned: record.pinned,
      workerId: record.workerId || undefined,
      parentTabId: record.nativeRootAgentId
        ? undefined
        : record.parentTabId,
      nativeRootAgentId: record.nativeRootAgentId || undefined,
      attentionMode: record.attentionMode,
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

/** True when an ordinary member has no row. `topologyTabs` gives that record no review, but the close command still closes it. */
export function hasUnreviewableMember(topology: TabCloseTopology, tabs: readonly Tab[]): boolean {
  const tabIds = new Set(tabs.map(tab => tab.id))
  return topology.ordinary.some(record => !tabIds.has(record.tabId))
}

export function buildWorktreeTabReview(
  view: TabView,
  state: LayoutState,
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
 * live-process busy confirmation on close. A viewer-only tab never owns a
 * worktree or a running process. The type checker refuses a new tab type
 * without an entry.
 * A `COMPUTER` tab has no folder, so it owns no worktree. Its close still asks about a use.
 */
const TAKES_PART_IN_CHECKOUT_CLOSE: Record<TabType, boolean> = {
  [TabType.UNSPECIFIED]: true,
  [TabType.AGENT]: true,
  [TabType.TERMINAL]: true,
  [TabType.FILE]: true,
  [TabType.BROWSER]: true,
  [TabType.IMAGE]: false,
  [TabType.ARTIFACT]: false,
  [TabType.ARTIFACT_GROUP]: false,
  [TabType.ARTIFACTS]: false,
  [TabType.USAGE]: false,
  [TabType.SIDE_CHATS]: false,
  [TabType.MEMORY]: false,
  [TabType.AUTOMATION]: false,
  [TabType.PREVIOUS_ATTEMPT]: false,
  [TabType.OVERVIEW]: false,
  [TabType.SEARCH]: false,
  [TabType.COMPUTER]: false,
}

/** A type that this app does not know, from a newer Hub, takes part. */
export function tabParticipatesInCheckoutClose(type: TabType): boolean {
  return TAKES_PART_IN_CHECKOUT_CLOSE[type] ?? true
}

/**
 * What a checkout inspection is for:
 * - 'review' reads all that the dialog shows, and prepares the removals.
 * - 'confirm' rechecks a shown review. It skips the walk through the files,
 *   because InspectWorktreeRemoval walks each worktree that the user deletes.
 */
export type CheckoutInspectionPurpose = 'review' | 'confirm'

export async function inspectCheckoutSet(tabs: readonly Tab[], purpose: CheckoutInspectionPurpose) {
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
        prepareCheckoutActions: purpose === 'review',
        skipTreeWalk: purpose === 'confirm',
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
  closeGuard?: ((id: string) => (() => Promise<boolean>) | undefined) | undefined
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
  worktreeOf: (tabId: string) => WorktreeCloseChoice,
  excludeTabIds: ReadonlySet<string> | undefined,
  metadata?: Pick<TabMetadataStore, 'get'>,
): Map<string, ClosedTabItem[]> {
  const closedOrdinaryIds = new Set(topology.ordinary.map(tab => tab.tabId))
  const nativeRootByTabId = new Map(topology.native.map(tab => [tab.tabId, tab.nativeRootAgentId || undefined]))
  const recordable = tabs.filter((tab) => {
    if (excludeTabIds?.has(tab.id))
      return false
    if (closedOrdinaryIds.has(tab.id))
      return worktreeOf(tab.id).action !== WorktreeAction.REMOVE
    const rootId = nativeRootByTabId.get(tab.id) ?? tab.nativeRootAgentId
    return Boolean(rootId) && !closedOrdinaryIds.has(rootId!)
  })
  return captureClosedTabsByWorkspace(recordable, metadata)
}

/**
 * Closes the tabs at the Hub, and then on their Workers. `worktreeOf` gives
 * the answer of the user about the worktree of each tab. Without it, nobody
 * asked the user.
 */
export async function commitTabTopology(
  deps: CommitTabTopologyDeps,
  topology: TabCloseTopology,
  tabs: readonly Tab[],
  structure?: StructuralClosePlan,
  worktreeOf: (tabId: string) => WorktreeCloseChoice = () => NO_WORKTREE_CHOICE,
  history?: CommitCloseHistory,
) {
  const bridge = getLayoutBridge()
  if (!bridge)
    return { status: 'unavailable' as const, error: 'The workspace is not ready to close these tabs.' }
  const closedRecords = [
    ...topology.ordinary,
    ...topology.native,
  ]
  // The command includes native descendants that can have no display row.
  const labels = new Map(tabs.map(tab => [
    tab.id,
    tabDisplayLabel(tab),
  ]))
  const topologyAccount = closeState()?.userId
  const closeTargets = closedRecords.map(tab => ({
    tabId: tab.tabId,
    tabType: tab.tabType,
    label: labels.get(tab.tabId) ?? '',
  }))
  if (!structure && closedRecords.length === 0) {
    return {
      status: 'committed' as const,
      closeTargets,
      results: new Map<string, Promise<TabCloseOutcome | undefined>>(),
      isCurrent: () => getLayoutBridge() === bridge,
    }
  }
  const cmd = structure
    ? structure.buildCommand(topology, [])
    : buildCloseTabsCommand(topology)
  for (const { tabId } of closedRecords) {
    const guard = deps.closeGuard?.(tabId)
    if (guard && (!await guard() || getLayoutBridge() !== bridge || closeState()?.userId !== topologyAccount))
      return { status: 'cancelled' as const, error: undefined }
  }
  const closedByWorkspace = deps.onTabsClosed
    ? captureRecordableClosedTabs(topology, tabs, worktreeOf, history?.excludeTabIds, deps.metadata)
    : undefined
  const moves = structure?.projectedPromotions
  const projected = moves && deps.layoutStore.placement.bind(moves, (result, effects) => {
    if (result.kind === 'committed' && getLayoutBridge() === bridge && closeState()?.userId === topologyAccount)
      structure.onCommitted?.(new Map(effects?.promotions.map(p => [p.fromTileId, p.toTileId])))
  })
  const releaseDrafts = structure?.deferDraftRelocation?.()
  let response: Awaited<ReturnType<typeof bridge.commit>>
  try {
    response = projected
      ? await bridge.commit(cmd, { ...projected, reportRejection: false })
      : await bridge.submitConfirmed(cmd)
    if (response.kind === 'committed' && !projected && getLayoutBridge() === bridge && closeState()?.userId === topologyAccount)
      structure?.onCommitted?.()
  }
  finally {
    releaseDrafts?.()
  }
  if (response.kind !== 'committed') {
    const rejectedReason = response.kind === 'rejected'
      && typeof response.reason === 'object'
      && response.reason !== null
      && 'reason' in response.reason
      ? (response.reason as { reason: LayoutCommandRejectionReason }).reason
      : LayoutCommandRejectionReason.UNSPECIFIED
    const stale = response.kind === 'rejected' && (
      rejectedReason === LayoutCommandRejectionReason.TAB_SUBTREE_CHANGED
      || rejectedReason === LayoutCommandRejectionReason.NOT_FOUND
      || rejectedReason === LayoutCommandRejectionReason.TAB_PINNED
    )
    return {
      status: stale ? 'stale' as const : response.kind,
      error: response.kind === 'rejected'
        ? `The Hub refused to close these tabs. ${rejectionLabel(response.reason)}`
        : 'The Hub could not confirm this close. Check the current workspace tabs.',
    }
  }
  if (getLayoutBridge() !== bridge || closeState()?.userId !== topologyAccount)
    return { status: 'unknown' as const, error: 'The account changed before the close result arrived.' }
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
            void removeEmptyFloatingWindow(deps.layoutStore, deps.floatingWindowStore, deps.view, tab.tileId, tab.workspaceId)
          }
        }
        catch (error) {
          showWarnToast(`Closed ${tabDisplayLabel(tab)}, but cleanup could not finish.`, error)
        }
        return undefined
      }
      try {
        return await deps.closeTabWithAction(tab, worktreeOf(tab.id), true)
      }
      catch (error) {
        showWarnToast(`Closed ${tabDisplayLabel(tab)}, but cleanup could not finish.`, error)
        return undefined
      }
    })(),
  ] as const))
  const isCurrent = () => getLayoutBridge() === bridge && closeState()?.userId === topologyAccount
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
        showDeletionToast(cleanup && !cleanup.keptReason
          ? `Deleted worktree ${path} and branch ${cleanup.branchName}.`
          : `Deleted worktree ${path}.`, deletedBranchCommit(cleanup))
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
