import type { CloseCheckout, CloseTabTreeReview } from './CloseTabTreeDialog'
import type { TabBusyProbe } from './tabBusyProbe'
import type { ActiveCloseTree, CommitTabTopologyDeps, StructuralClose } from './tabCloseTopology'
import type { TabRecord, UserCrdtState } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import type { Tab } from '~/stores/tab.types'
import { toJsonString } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createSignal } from 'solid-js'
import { workerClient } from '~/api/clients'
import { workerAgent, workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { worktreeRemovalForceReasons } from '~/components/workspace/WorktreeForceWarning'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ReviewedPushOutcome } from '~/generated/proto/leapmux/v1/git_pb'
import { HLCSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { ctxFromBridge, getCRDTBridge } from '~/lib/crdt/bridge'
import { hlcIsZero } from '~/lib/crdt/hlc'
import { newBatch, setTabParent, tombstoneTab } from '~/lib/crdt/ops'
import { directOrdinaryChildren, ordinaryTabRecord, planTabClose, tabWorkspaces } from '~/lib/crdt/tabHierarchy'
import { formatErrorMessage } from '~/lib/errors'
import { closedTabItemFromTab } from '~/stores/closedTabs.store'
import { agentDescendants, descendantAgentTabs, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { closeCheckoutKey } from './CloseTabTreeDialog'
import {
  captureClosedTabsByWorkspace,
  closeCheckoutFingerprint,
  closeState,
  commitTabTopology,
  hasUnreviewableMember,
  inspectCheckoutSet,
  refreshCloseState,
  reportCloseRequest,
  sameCheckoutReview,
  startCheckoutRemoval,
  topologyTabs,
  unplacedGroupMemberMessage,
} from './tabCloseTopology'
import { removeEmptyFloatingWindow } from './tileLifecycle'
import { rejectionLabel } from './useOpsSubmitter'

interface UseTabTreeCloseDeps extends CommitTabTopologyDeps {
  busyProbe: Pick<TabBusyProbe, 'checkMany'>
  addClosingTabKey: (key: string) => void
  removeClosingTabKey: (key: string) => void
}

export function useTabTreeClose(deps: UseTabTreeCloseDeps) {
  const { view, layoutStore, floatingWindowStore } = deps
  const [closeTree, setCloseTree] = createSignal<ActiveCloseTree | null>(null)
  let closeTreeInFlight = false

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

  async function reviewTabTreeClose(seeds: readonly Tab[], structure: StructuralClose | undefined, forceReview: boolean, state: UserCrdtState | null | undefined): Promise<boolean> {
    const bridge = getCRDTBridge()
    if (!state || !bridge) {
      if (structure)
        showWarnToast('The layout is unavailable. Reopen the close action to try again.')
      return false
    }
    const affectedWorkspaces = [
      ...new Set(structure
        ? [structure.workspaceId]
        : seeds.map(tab => tab.workspaceId)),
    ]
    const isCurrent = () => getCRDTBridge() === bridge && closeState()?.userId === state.userId
    // Every ordinary member needs a review before the batch tombstones it.
    let unreviewableMember = false
    const capture = (snapshot: UserCrdtState) => {
      unreviewableMember = false
      const plan = structure?.build(ctxFromBridge(bridge), snapshot)
      if (structure && !plan)
        return undefined
      const selectedIds = plan
        ? plan.ops.flatMap(op => op.body.case === 'tombstoneTab' && op.body.value.tab
            ? [op.body.value.tab.tabId]
            : [])
        : seeds.map(tab => tab.id)
      const topology = planTabClose(snapshot, selectedIds, !structure)
      const tabs = topologyTabs(view, topology, snapshot)
      if (hasUnreviewableMember(topology, tabs)) {
        unreviewableMember = true
        return undefined
      }
      if (!structure && !tabs.length)
        return undefined
      return {
        plan,
        topology,
        tabs,
        ordinary: tabs.filter(tab => tab.parentTabId !== undefined),
      }
    }
    const buildReview = async ({ tabs, ordinary }: NonNullable<ReturnType<typeof capture>>, prepareCheckoutActions: boolean) => {
      const [{ busyTabs, errors }, checkoutSet] = await Promise.all([
        deps.busyProbe.checkMany(ordinary),
        inspectCheckoutSet(ordinary, prepareCheckoutActions),
      ])
      return {
        tabs,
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
      const result = await commitTabTopology(deps, captured.topology, captured.tabs, captured.plan)
      if (result.status !== 'stale') {
        if (result.error)
          showWarnToast(result.error)
        return result.error === undefined
      }
      const fresh = await refreshCloseState(affectedWorkspaces)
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
    let refreshRequired = false
    const initialReview = await buildReview(current, true)
    if (!isCurrent())
      return false
    return await new Promise<boolean>((resolve) => {
      const finish = (closed: boolean) => {
        setCloseTree(null)
        resolve(closed)
      }
      const updateReview = (review: CloseTabTreeReview) =>
        setCloseTree(previous => previous?.kind === 'close'
          ? { ...previous, review }
          : previous)
      const refreshReview = async () => {
        refreshRequired = true
        const fresh = await refreshCloseState(affectedWorkspaces)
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
        current = replacement
        updateReview(await buildReview(current, true))
        refreshRequired = false
        return 'The tabs or layout changed. Confirm the new review.'
      }
      setCloseTree({
        kind: 'close',
        review: initialReview,
        cancel: () => finish(false),
        ...(structure?.onMove
          ? {
              move: () => {
                finish(false)
                structure.onMove?.()
              },
            }
          : {}),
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
          const refreshed = await buildReview(current, true)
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
        confirm: async (selected) => {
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
          const refreshed = await buildReview(current, false)
          if (!sameCheckoutReview(review, refreshed)) {
            updateReview(await buildReview(current, true))
            return 'The checkout review changed. Confirm the new checkout choices.'
          }
          const removals = review.checkouts.filter(row => selected.has(closeCheckoutKey(row)))
          const proofs = await Promise.all(removals.map(async (row) => {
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
          const blocked = proofs.find(Boolean)
          if (blocked) {
            updateReview(await buildReview(current, true))
            return blocked
          }
          if (!isCurrent()) {
            finish(false)
            return undefined
          }
          const removedTabIds = new Set(removals.flatMap(row => row.review.tabs.map(t => t.tabId)))
          const keptOrdinary = current.ordinary.filter(tab => !removedTabIds.has(tab.id))
          const closedByWorkspace = captureClosedTabsByWorkspace(keptOrdinary, deps.metadata)
          const outcome = await commitTabTopology(deps, current.topology, current.tabs, current.plan)
          if (outcome.status === 'stale')
            return refreshReview()
          if (outcome.status !== 'committed') {
            finish(false)
            showWarnToast(outcome.error)
            return undefined
          }
          setCloseTree(null)
          if (outcome.isCurrent()) {
            for (const [wsId, items] of closedByWorkspace)
              deps.onTabsClosed?.(wsId, items, { showUndoToast: false })
          }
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
        },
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

  function staleTabRecovery(state: UserCrdtState, tab: Tab) {
    const record = state.tabs[tab.id]
    if (!ordinaryTabRecord(record) || record.workerId?.value !== tab.workerId
      || tabWorkspaces(state)(record.tileId?.value ?? '') !== tab.workspaceId) {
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
      const initial = await refreshCloseState([tab.workspaceId])
      const first = initial && staleTabRecovery(initial, tab)
      if (!first || !initial)
        return false
      let reviewed = first
      const edgeSignature = (records: TabRecord[]) => records.map(record => JSON.stringify([
        record.tabId,
        record.tabType,
        record.parentTabId?.value,
        record.parentTabId?.hlc && toJsonString(HLCSchema, record.parentTabId.hlc),
      ])).sort().join('\n')
      const hintsOf = (state: UserCrdtState, recovery: typeof first): string[] => [
        'The tab’s Worker is unavailable. Remove this tab from the workspace layout.',
        ...topologyTabs(view, { ordinary: recovery.children, native: [], plans: [] }, state)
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
            const bridge = getCRDTBridge()
            const state = await refreshCloseState([tab.workspaceId])
            const current = state && staleTabRecovery(state, tab)
            if (!bridge?.commit || !state || !current || getCRDTBridge() !== bridge)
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
            const ctx = ctxFromBridge(bridge)
            const batch = newBatch([
              ...current.children.map(child => setTabParent(ctx, child.tabType, child.tabId, '')),
              tombstoneTab(ctx, current.record.tabType, current.record.tabId),
            ])
            const result = await bridge.commit(batch)
            if (getCRDTBridge() !== bridge || closeState()?.userId !== state.userId) {
              finish(false)
              return undefined
            }
            if (result.kind !== 'committed') {
              return result.kind === 'rejected'
                ? `The Hub refused this layout recovery. ${rejectionLabel(result.rejection.reason)}`
                : 'The Hub could not confirm the layout recovery. Check the current workspace tabs.'
            }
            if (tab.type === TabType.AGENT)
              deps.retireAgentTabLocally(tab.id)
            if (tab.tileId)
              removeEmptyFloatingWindow(layoutStore, floatingWindowStore, view, tab.tileId, tab.workspaceId)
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

  async function closeNativeView(tab: Tab, record: TabRecord, state: UserCrdtState): Promise<boolean> {
    const bridge = getCRDTBridge()
    const account = state.userId
    const key = tabKey(tab)
    const rootId = record.nativeRootAgentId?.value
    const workerId = record.workerId?.value
    const inSameLineage = (candidate: TabRecord | undefined) => candidate !== undefined
      && candidate.tabType === TabType.AGENT && hlcIsZero(candidate.tombstoneAt)
      && candidate.nativeRootAgentId?.value === rootId && candidate.workerId?.value === workerId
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
          showWarnToast('Could not check the full transcript lineage. Closing known views.', error)
        }
      }
      const current = closeState()
      if (getCRDTBridge() !== bridge || !current || current.userId !== account || !inSameLineage(current.tabs[tab.id]))
        return false
      const seeds = [
        tab.id,
        ...descendants.filter(id => inSameLineage(current.tabs[id])),
      ]
      const topology = planTabClose(current, seeds, true)
      const closedItem = closedTabItemFromTab(tab, deps.metadata?.get(tab.id))
      const outcome = await commitTabTopology(deps, topology, topologyTabs(view, topology, current))
      if (outcome.status !== 'committed') {
        showWarnToast(outcome.error)
        return false
      }
      if (closedItem && outcome.isCurrent())
        deps.onTabsClosed?.(tab.workspaceId, [closedItem], { showUndoToast: true })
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
