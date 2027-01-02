import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabBusyProbe } from './tabBusyProbe'
import type { ActiveCloseTree, CheckoutInspectionPurpose, CommitTabTopologyDeps, StructuralClose } from './tabCloseTopology'
import type { LayoutState, LayoutTab } from '~/lib/layout'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerClient } from '~/api/clients'
import { workerAgent, workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { worktreeRemovalForceReasons } from '~/components/workspace/ForceDeleteWarning'
import { TabIdentSchema, TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedPushOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import {
  CloseTabsCommandSchema,
  LayoutCommandSchema,
  SetTabParentCommandSchema,
} from '~/generated/proto/leapmux/v1/layout_pb'
import { formatErrorMessage } from '~/lib/errors'
import {
  directOrdinaryChildren,
  getLayoutBridge,
  ordinaryTabRecord,
  planTabClose,
  tabWorkspaces,
} from '~/lib/layout'
import { pinnedCloseBlockers } from '~/lib/layout/reducer'
import { agentDescendants, descendantAgentTabs, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { KEEP_WORKTREE, NO_WORKTREE_CHOICE } from './closeTabOnWorker'
import { asksAboutWorktree, closeCheckoutKey } from './CloseTabTreeDialog'
import {
  closeCheckoutFingerprint,
  closeState,
  commitTabTopology,
  hasUnreviewableMember,
  inspectCheckoutSet,
  refreshCloseState,
  refusePinnedClose,
  reportCloseRequest,
  sameCheckoutReview,
  startCheckoutRemoval,
  topologyTabs,
  unplacedGroupMemberMessage,
} from './tabCloseTopology'
import { removeEmptyFloatingWindow } from './tileLifecycle'
import { rejectionLabel } from './useLayoutRuntime'

interface UseTabTreeCloseDeps extends CommitTabTopologyDeps {
  busyProbe: Pick<TabBusyProbe, 'checkMany'>
  addClosingTabKey: (key: string) => void
  removeClosingTabKey: (key: string) => void
}

export function useTabTreeClose(deps: UseTabTreeCloseDeps) {
  const { view, layoutStore, floatingWindowStore } = deps
  const [closeTree, setCloseTree] = createSignal<ActiveCloseTree | null>(null)
  let closeTreeInFlight = false

  /** Marks the tabs as closing while `work` runs. */
  async function whileClosing<T>(tabs: readonly Tab[], work: () => Promise<T>): Promise<T> {
    const keys = tabs.map(tabKey)
    keys.forEach(deps.addClosingTabKey)
    try {
      return await work()
    }
    finally {
      keys.forEach(deps.removeClosingTabKey)
    }
  }

  async function closeTabTree(seeds: readonly Tab[], structure?: StructuralClose, forceReview = false, state = closeState()): Promise<boolean> {
    if (closeTreeInFlight)
      return false
    closeTreeInFlight = true
    try {
      return await reviewTabTreeClose(seeds, structure, forceReview, state)
    }
    finally {
      closeTreeInFlight = false
    }
  }

  async function reviewTabTreeClose(seeds: readonly Tab[], structure: StructuralClose | undefined, forceReview: boolean, state: LayoutState | null | undefined): Promise<boolean> {
    const bridge = getLayoutBridge()
    if (!state || !bridge) {
      if (structure)
        showWarnToast('The layout is unavailable. Reopen the close action to try again.')
      return false
    }
    const isCurrent = () => getLayoutBridge() === bridge && closeState()?.userId === state.userId
    // Every ordinary member needs a review before the close command commits.
    let unreviewableMember = false
    const capture = (snapshot: LayoutState) => {
      unreviewableMember = false
      const plan = structure?.build(snapshot)
      if (structure && !plan)
        return undefined
      const selectedIds = plan
        ? plan.physicalTabs.map(tab => tab.tabId)
        : seeds.map(tab => tab.id)
      const topology = planTabClose(snapshot, selectedIds, !structure)
      const tabs = topologyTabs(view, topology, snapshot)
      if (hasUnreviewableMember(topology, tabs)) {
        unreviewableMember = true
        return undefined
      }
      if (!structure && !tabs.length)
        return undefined
      const ordinaryIds = new Set(topology.ordinary.map(tab => tab.tabId))
      return {
        plan,
        topology,
        tabs,
        ordinary: tabs.filter(tab => ordinaryIds.has(tab.id)),
        // A structural command does not close a native view on another tile, but
        // the Worker retires that view with its root agent. So the user must see it.
        reviewed: structure
          ? topologyTabs(view, planTabClose(snapshot, selectedIds, true), snapshot)
          : tabs,
      }
    }
    type Captured = NonNullable<ReturnType<typeof capture>>
    const isPinBlocked = ({ reviewed }: Captured) => reviewed.some(tab => tab.pinned)
    const buildReview = async (captured: Captured, purpose: CheckoutInspectionPurpose) => {
      const { ordinary, reviewed } = captured
      // The dialog cannot confirm this close, so the user need not wait for the
      // Workers. `confirm` asks them after the unpin.
      if (isPinBlocked(captured))
        return { tabs: reviewed, busy: [], checkouts: [], hints: [] }
      const [{ busyTabs, errors }, checkoutSet] = await Promise.all([
        deps.busyProbe.checkMany(ordinary),
        inspectCheckoutSet(ordinary, purpose),
      ])
      return {
        tabs: reviewed,
        busy: busyTabs,
        checkouts: checkoutSet.checkouts,
        hints: [
          ...checkoutSet.hints,
          ...errors.map(error => formatErrorMessage(error, 'The Worker could not check tab activity.')),
        ],
      }
    }
    let captured = capture(state)
    if (!captured) {
      if (unreviewableMember)
        showWarnToast(unplacedGroupMemberMessage)
      else if (structure)
        showWarnToast('The layout changed. Reopen the close action to review its current contents.')
      return false
    }
    if (!forceReview && captured.tabs.length === 0) {
      if (captured.plan?.prepareClose && !await captured.plan.prepareClose())
        return false
      if (!isCurrent())
        return false
      const result = await commitTabTopology(deps, captured.topology, captured.tabs, captured.plan)
      if (result.status !== 'stale') {
        if (result.error)
          showWarnToast(result.error)
        return result.error === undefined
      }
      const fresh = await refreshCloseState()
      captured = fresh && capture(fresh)
      if (!captured) {
        // An empty target holds no member that can lose its workspace, so a
        // capture that fails on a fresh state means that the target changed.
        showWarnToast(fresh
          ? 'The layout changed. Reopen the close action to review its current contents.'
          : 'The Hub could not check the current layout. Try the close again.')
        return false
      }
    }
    let current = captured
    // Whether the review lacks the answers of the Workers, or is out of date.
    let refreshRequired = isPinBlocked(current)
    const initialReview = await whileClosing(current.reviewed, () => buildReview(current, 'review'))
    if (!isCurrent())
      return false
    return await new Promise<boolean>((resolve) => {
      const finish = (closed: boolean) => {
        setCloseTree(null)
        resolve(closed)
      }
      const moveFor = (captured: Captured) => {
        const move = captured.plan?.onMove
        return move && (() => {
          if (isCurrent() && current === captured) {
            finish(false)
            move()
          }
        })
      }
      const updateReview = (review: CloseTabTreeReview) =>
        setCloseTree(previous => previous?.kind === 'close'
          ? { ...previous, review }
          : previous)
      const refreshReview = async () => {
        refreshRequired = true
        const fresh = await refreshCloseState()
        if (!fresh)
          return 'The Hub could not check the current tab set. Try again to refresh the review.'
        const replacement = capture(fresh)
        if (!replacement) {
          finish(false)
          showWarnToast(unreviewableMember
            ? unplacedGroupMemberMessage
            : 'The original close target is no longer available.')
          return undefined
        }
        const review = await buildReview(replacement, 'review')
        if (!isCurrent())
          return undefined
        current = replacement
        setCloseTree(previous => previous?.kind === 'close'
          ? { ...previous, review, move: moveFor(replacement) }
          : previous)
        refreshRequired = isPinBlocked(current)
        // The dialog shows its own alert for a pinned tab.
        return refreshRequired
          ? undefined
          : 'The tabs or layout changed. Confirm the new review.'
      }
      setCloseTree({
        kind: 'close',
        review: initialReview,
        cancel: () => finish(false),
        move: moveFor(current),
        preparePush: async ({ workerId, review }) => {
          try {
            // The Worker limits its own wait for the remote.
            const { push, unavailableReason } = await workerGit.prepareReviewedPush(workerId, {
              workingDir: review.pushWorkingDir,
              checkoutPath: review.checkoutPath,
              branchName: review.branchName,
              headSha: review.headSha,
            }, { waitWhileConnected: true, retryUnavailable: false })
            return push?.selectionId
              ? { push }
              : { unavailableReason: unavailableReason || 'The Worker could not prepare this push. Try again.' }
          }
          catch (error) {
            return { unavailableReason: formatErrorMessage(error, 'The Worker could not check this push. Try again.') }
          }
        },
        push: async (row, selection) => {
          if (!selection.selectionId)
            return 'The reviewed push selection is unavailable.'
          let message: string
          try {
            const result = await workerGit.pushBranch(row.workerId, {
              workingDir: selection.workingDir,
              reviewedPushSelectionId: selection.selectionId,
            })
            switch (result.reviewedOutcome) {
              case ReviewedPushOutcome.CONFIRMED:
                message = 'Pushed the reviewed commit.'
                break
              case ReviewedPushOutcome.REFUSED:
                message = `The Worker refused the reviewed push. ${result.reviewedErrorHint}`.trim()
                break
              default:
                message = `The remote update could not be confirmed. ${result.reviewedErrorHint}`.trim()
            }
          }
          catch {
            message = 'The remote update could not be confirmed. Review it before retrying.'
          }
          const refreshed = await buildReview(current, 'review')
          const active = closeTree()
          const previous = active?.kind === 'close'
            ? active.review.checkouts
            : []
          const previousByFingerprint = new Map<string, CloseCheckout>()
          for (const prior of previous) {
            if (prior !== row)
              previousByFingerprint.set(closeCheckoutFingerprint(prior), prior)
          }
          const checkouts = await Promise.all(refreshed.checkouts.map(async (next) => {
            const matching = previousByFingerprint.get(closeCheckoutFingerprint(next))
            if (!matching?.review.removalSelectionId)
              return next
            try {
              const proof = await workerGit.inspectWorktreeRemoval(matching.workerId, {
                path: matching.review.checkoutPath,
                removalSelectionId: matching.review.removalSelectionId,
                force: worktreeRemovalForceReasons(matching.review.worktreeRemovalVerdict).length > 0,
              })
              return proof.blockedReason ? next : matching
            }
            catch {
              return next
            }
          }))
          updateReview({ ...refreshed, checkouts })
          return message
        },
        confirm: selected => whileClosing(current.reviewed, async () => {
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          if (refreshRequired)
            return refreshReview()
          const active = closeTree()
          const review = active?.kind === 'close'
            ? active.review
            : undefined
          if (!review)
            return 'The close confirmation is no longer available.'
          const removals = review.checkouts.filter(row => selected.has(closeCheckoutKey(row)))
          const proveRemovals = () => Promise.all(removals.map(async (row) => {
            try {
              const result = await workerGit.inspectWorktreeRemoval(row.workerId, {
                path: row.review.checkoutPath,
                removalSelectionId: row.review.removalSelectionId,
                force: worktreeRemovalForceReasons(row.review.worktreeRemovalVerdict).length > 0,
              })
              return result.blockedReason
            }
            catch {
              return `The Worker could not verify ${row.review.checkoutPath}. Review it again or keep it on disk.`
            }
          }))
          const [refreshed, proofs] = await Promise.all([buildReview(current, 'confirm'), proveRemovals()])
          if (!sameCheckoutReview(review, refreshed)) {
            updateReview(await buildReview(current, 'review'))
            return 'The checkout review changed. Confirm the new checkout choices.'
          }
          const blocked = proofs.find(Boolean)
          if (blocked) {
            updateReview(await buildReview(current, 'review'))
            return blocked
          }
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          const tabIdsOf = (rows: readonly CloseCheckout[]) => new Set(rows.flatMap(row => row.review.tabs.map(t => t.tabId)))
          const removedTabIds = tabIdsOf(removals)
          const keptTabIds = tabIdsOf(review.checkouts.filter(row => asksAboutWorktree(row.review) && !removals.includes(row)))
          // The deletion runs after the close, and the Worker can still refuse it.
          // So a tab of a worktree that goes must not carry a Keep.
          const worktreeOf = (tabId: string) => keptTabIds.has(tabId) && !removedTabIds.has(tabId)
            ? KEEP_WORKTREE
            : NO_WORKTREE_CHOICE
          if (current.plan?.prepareClose && !await current.plan.prepareClose())
            return undefined
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          const outcome = await commitTabTopology(deps, current.topology, current.tabs, current.plan, worktreeOf, {
            excludeTabIds: removedTabIds,
            showUndoToast: false,
          })
          if (outcome.status === 'stale')
            return refreshReview()
          if (outcome.status !== 'committed') {
            finish(false)
            if (outcome.error)
              showWarnToast(outcome.error)
            return undefined
          }
          setCloseTree(null)
          if (removals.length) {
            reportCloseRequest(outcome)
            // The Worker waits for the closing tabs, so the guard against a
            // second tree close is released once the Hub committed this one.
            if (outcome.isCurrent()) {
              for (const row of removals) {
                startCheckoutRemoval(
                  row.workerId,
                  row.review.checkoutPath,
                  row.review.removalSelectionId,
                  [...row.review.tabs],
                  worktreeRemovalForceReasons(row.review.worktreeRemovalVerdict).length > 0,
                  { ...outcome, onCheckoutRemoved: deps.onCheckoutRemoved },
                )
              }
            }
          }
          resolve(true)
          return undefined
        }),
      })
    })
  }

  async function workerMissing(workerId: string): Promise<boolean> {
    try {
      await workerClient.getWorker({ workerId })
      return false
    }
    catch (error) {
      return error instanceof ConnectError && error.code === Code.NotFound
    }
  }

  function staleTabRecovery(state: LayoutState, tab: Tab) {
    const record = state.tabs[tab.id]
    if (!ordinaryTabRecord(record) || record.workerId !== (tab.workerId ?? '')
      || tabWorkspaces(state)(record.tileId) !== tab.workspaceId) {
      return undefined
    }
    return {
      record,
      children: directOrdinaryChildren(state, tab.id),
    }
  }

  async function reviewLostWorkerTab(tab: Tab): Promise<boolean> {
    if (closeTreeInFlight)
      return false
    closeTreeInFlight = true
    try {
      const initial = await refreshCloseState()
      const first = initial && staleTabRecovery(initial, tab)
      if (!first || !initial)
        return false
      if (refusePinnedClose(tab.id, pinnedCloseBlockers(initial, new Set([tab.id]))))
        return false
      let reviewed = first
      const edgeSignature = (records: LayoutTab[]) => records.map(record => JSON.stringify([
        record.tabId,
        record.tabType,
        record.parentTabId,
        record.parentRev.toString(),
      ])).sort().join('\n')
      const hintsOf = (state: LayoutState, recovery: typeof first): string[] => [
        'The tab’s Worker is unavailable. Remove this tab from the workspace layout.',
        ...topologyTabs(view, { ordinary: recovery.children, native: [], guards: [] }, state)
          .map(child => `${tabDisplayLabel(child)} will move to the top level.`),
      ]
      return await new Promise<boolean>((resolve) => {
        const finish = (removed: boolean) => {
          setCloseTree(null)
          resolve(removed)
        }
        setCloseTree({
          kind: 'lost-worker-recovery',
          tabs: [tab],
          hints: hintsOf(initial, reviewed),
          cancel: () => finish(false),
          confirm: async () => {
            const bridge = getLayoutBridge()
            const state = await refreshCloseState()
            const current = state && staleTabRecovery(state, tab)
            if (!bridge || !state || !current || getLayoutBridge() !== bridge)
              return 'The Hub could not confirm the stale tab and its direct children.'
            if (edgeSignature([reviewed.record, ...reviewed.children]) !== edgeSignature([current.record, ...current.children])) {
              reviewed = current
              setCloseTree(previous => previous?.kind === 'lost-worker-recovery'
                ? {
                    ...previous,
                    hints: hintsOf(state, current),
                  }
                : previous)
              return 'The tab or its direct children changed. Confirm the new review.'
            }
            const cmd = create(LayoutCommandSchema, {
              kind: {
                case: 'closeTabs',
                value: create(CloseTabsCommandSchema, {
                  tabs: [
                    create(TabIdentSchema, { tabType: current.record.tabType, tabId: current.record.tabId }),
                  ],
                  reparents: current.children.map(child => create(SetTabParentCommandSchema, {
                    tab: create(TabIdentSchema, { tabType: child.tabType, tabId: child.tabId }),
                    parentTabId: '',
                  })),
                }),
              },
            })
            const result = await bridge.submitConfirmed(cmd)
            if (getLayoutBridge() !== bridge || closeState()?.userId !== state.userId) {
              finish(false)
              return undefined
            }
            if (result.kind !== 'committed') {
              return result.kind === 'rejected'
                ? `The Hub refused this layout recovery. ${rejectionLabel(result.reason)}`
                : 'The Hub could not confirm the layout recovery. Check the current workspace tabs.'
            }
            if (tab.type === TabType.AGENT)
              deps.retireAgentTabLocally(tab.id)
            if (tab.tileId)
              void removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
            finish(true)
            return undefined
          },
        })
      })
    }
    finally {
      closeTreeInFlight = false
    }
  }

  async function closeNativeView(tab: Tab, record: LayoutTab, state: LayoutState): Promise<boolean> {
    const bridge = getLayoutBridge()
    const account = state.userId
    const key = tabKey(tab)
    const rootId = record.nativeRootAgentId
    const workerId = record.workerId
    const inSameLineage = (candidate: LayoutTab | undefined) => candidate !== undefined
      && candidate.tabType === TabType.AGENT
      && candidate.nativeRootAgentId === rootId && candidate.workerId === workerId
    deps.addClosingTabKey(key)
    try {
      let descendants = descendantAgentTabs(view.all(), tab.id).map(child => child.id)
      if (workerId && Object.values(state.tabs).some(candidate => candidate.tabId !== tab.id && inSameLineage(candidate))) {
        try {
          const { agents } = await workerAgent.listAgents(workerId, {
            tabIds: [tab.id],
            includeDescendants: true,
            lineageOnly: true,
          })
          descendants = agentDescendants(agents, tab.id).map(child => child.id)
        }
        catch (error) {
          showWarnToast('LeapMux could not find every tab of this chat. It closes the tabs that it knows.', error)
        }
      }
      const current = closeState()
      if (getLayoutBridge() !== bridge || !current || current.userId !== account || !inSameLineage(current.tabs[tab.id]))
        return false
      const seeds = [
        tab.id,
        ...descendants.filter(id => inSameLineage(current.tabs[id])),
      ]
      const topology = planTabClose(current, seeds, true)
      if (refusePinnedClose(tab.id, pinnedCloseBlockers(current, new Set(seeds))))
        return false
      const closingTabs = topologyTabs(view, topology, current)
      const outcome = await commitTabTopology(deps, topology, closingTabs, undefined, undefined, {
        showUndoToast: wsId => wsId === tab.workspaceId,
      })
      if (outcome.status !== 'committed') {
        if (outcome.error)
          showWarnToast(outcome.error)
        return false
      }
      return true
    }
    finally {
      deps.removeClosingTabKey(key)
    }
  }

  return {
    closeTree,
    closeTabTree,
    workerMissing,
    reviewLostWorkerTab,
    closeNativeView,
  }
}
