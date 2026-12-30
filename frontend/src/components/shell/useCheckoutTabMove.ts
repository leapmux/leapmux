import type { useWorkspaceCreation, WorkspaceCreationRequest } from './useWorkspaceCreation'
import type { CheckoutPlace, TabNode, TabTree } from '~/components/workspace/workspaceTabTree.model'
import type { LayoutState } from '~/lib/layout'
import type { createLayoutStore } from '~/stores/layout.store'
import type { createSectionStore } from '~/stores/section.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { create } from '@bufbuild/protobuf'
import { workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { flattenTabNodes } from '~/components/workspace/workspaceTabTree.model'
import { ExpectedTabHierarchySchema, ExpectedTabParentSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { getLayoutBridge } from '~/lib/layout'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { titleFromCheckout } from '~/lib/workspaceTitle'
import { isSubagentTab, tabKey } from '~/stores/tab.helpers'
import { commitMoveTab, commitTabParent, sidebarTabRef } from '~/stores/tabOps'
import { floatingWindowCleanupId } from '~/stores/tileOps'
import { cleanupDisposedSourceWindow } from './tileLifecycle'
import { isDefinitiveWorkspaceCreationError } from './useWorkspaceCreation'

interface CheckoutTabMoveDeps {
  creation: Pick<ReturnType<typeof useWorkspaceCreation>, 'createWorkspace' | 'waitForFirstTile'>
  sectionStore: ReturnType<typeof createSectionStore>
  view: TabView
  selection: TabSelectionStore
  tree: (workspaceId: string) => TabTree
  layoutStore: ReturnType<typeof createLayoutStore>
  focusTile: (tileId: string, workspaceId?: string) => void
  selectWorkspace: (workspaceId: string) => void
}

const NO_TAB_LEFT = 'No tab moved, because the tabs of this checkout closed.'

/** What happens to the new workspace when every tab moved. After a failed move it always opens. */
export type AfterCheckoutMove = 'open' | 'leave'

/**
 * Moves the tabs of one checkout to a workspace of their own.
 *
 * Each move is its own command, so some can fail. A failed move leaves its tab where it was,
 * and the user sees how many tabs stayed.
 */
export function useCheckoutTabMove(deps: CheckoutTabMoveDeps) {
  const { creation, sectionStore, view } = deps
  const running = new Set<string>()

  /** Create the workspace, and repeat an unknown result once with the same ID. */
  async function createConfirmed(request: WorkspaceCreationRequest, current: () => boolean): Promise<string> {
    let { workspaceId } = request
    for (let repeated = false; ; repeated = true) {
      try {
        return await creation.createWorkspace({ ...request, workspaceId }, (newId) => {
          workspaceId = newId
        })
      }
      catch (err) {
        // A repeat after an account change creates the workspace in the other account.
        if (repeated || !current() || isDefinitiveWorkspaceCreationError(err))
          throw err
      }
    }
  }

  /** Ask the Worker for the title of a checkout. The tree cannot tell a detached `HEAD`, whose commit it shows as a branch. */
  async function titleOf({ workerId, gitToplevel, branchName }: CheckoutPlace, current: () => boolean): Promise<string> {
    try {
      const { repoRoot, attachedBranch } = await workerGit.getGitInfo(workerId, { path: gitToplevel })
      // The base that the user chose for a review is no default. A repository without a default base has no default branch.
      const defaultBase = attachedBranch && current()
        ? await workerGit.listGitBranchChanges(workerId, { path: gitToplevel, baseRef: '' }).then(({ baseRef }) => baseRef, () => '')
        : ''
      return titleFromCheckout({ repoRoot: repoRoot || gitToplevel, branch: attachedBranch, defaultBase })
    }
    catch {
      return titleFromCheckout({ repoRoot: gitToplevel, branch: branchName ?? '', defaultBase: '' })
    }
  }

  /** The tab as it is now, unless it closed or left its workspace in the meantime. */
  const liveTab = (tab: Tab, workspaceId: string) => {
    const live = view.get(tabKey(tab))
    return live?.workspaceId === workspaceId
      ? live
      : undefined
  }

  /** The tabs of a checkout as they are now, in the order of the sidebar. */
  const checkoutNodes = (workspaceId: string, key: string): TabNode[] =>
    deps.tree(workspaceId)
      .places
      .find(place => place.key === key)
      ?.nodes ?? []

  /** One move of a checkout, and what it did so far. */
  interface MoveRun {
    readonly from: string
    readonly to: string
    readonly tileId: string
    /** The tabs that this run moved or could not move. */
    readonly tried: Set<string>
    readonly current: () => boolean
    moved: number
    stayed: number
    uncertain: boolean
    lostLinks: number
  }

  function stopBranch(node: TabNode, run: MoveRun, unknown: boolean) {
    for (const tab of flattenTabNodes([node])) {
      const key = tabKey(tab)
      if (!unknown && !run.tried.has(key))
        run.stayed++
      run.tried.add(key)
    }
    run.uncertain ||= unknown
  }

  // Each successful parent transfer detaches its captured ordinary children
  // exactly once. Never replace that expectation with a later parent edit.
  async function moveNode(node: TabNode, run: MoveRun, captured: LayoutState, parent?: string): Promise<void> {
    const tab = liveTab(node.tab, run.from)
    const before = captured.tabs[node.tab.id]!
    const state = getLayoutBridge()?.speculativeState()
    if (!tab || !state || !run.current()) {
      stopBranch(node, run, false)
      return
    }
    const ordinary = !isSubagentTab(tab)
    const parentRev = before.parentRev + (parent && ordinary ? 1n : 0n)
    const expectedHierarchy = ordinary
      ? create(ExpectedTabHierarchySchema, {
          parentTabId: parent ? '' : before.parentTabId,
          parentRev,
          children: node.children.filter(child => !isSubagentTab(child.tab)).map(child => sidebarTabRef(captured.tabs[child.tab.id]!)),
        })
      : undefined
    const cleanupFloatingWindowId = floatingWindowCleanupId(state, before.tileId, !!deps.layoutStore.drafts?.hasLiveDraftsOnTile(before.tileId))
    const outcome = await commitMoveTab(tab, run.tileId, {
      sourceWorkspaceId: run.from,
      sourceTileId: before.tileId,
      targetWorkspaceId: run.to,
      expectedHierarchy,
      cleanupFloatingWindowId,
    })
    if (!run.current())
      return
    if (outcome.kind !== 'committed') {
      stopBranch(node, run, outcome.kind === 'unknown')
      return
    }
    cleanupDisposedSourceWindow(deps.layoutStore, cleanupFloatingWindowId, before.tileId, run.from, outcome.value.effects, getLayoutBridge()?.confirmedState())
    run.tried.add(tabKey(tab))
    run.moved++
    if (parent && ordinary) {
      const moved = liveTab(tab, run.to)
      const result = moved && await commitTabParent(moved, parent, create(ExpectedTabParentSchema, {
        workspaceId: run.to,
        parentRev,
        parentTabId: '',
      }))
      if (!run.current())
        return
      if (result?.kind === 'unknown') {
        stopBranch(node, run, true)
        return
      }
      if (result?.kind !== 'committed')
        run.lostLinks++
    }
    for (const child of node.children) {
      if (!run.current())
        return
      await moveNode(child, run, captured, tab.id)
    }
  }

  /**
   * Move the tabs of `place` to a new workspace. It resolves the ID of that workspace when
   * every tab moved, and undefined otherwise.
   *
   * `place` can be older than the question that the user answered, and an agent opens and
   * closes tabs at any time. So this reads the tabs of the checkout again before each move.
   */
  async function moveCheckout(workspaceId: string, place: CheckoutPlace, after: AfterCheckoutMove): Promise<string | undefined> {
    const runKey = `${workspaceId}\0${place.key}`
    if (running.has(runKey))
      return undefined
    if (checkoutNodes(workspaceId, place.key).length === 0) {
      showWarnToast(NO_TAB_LEFT)
      return undefined
    }
    running.add(runKey)
    try {
      const current = sectionStore.captureSectionAccount()
      const title = await titleOf(place, current)
      if (!current())
        return undefined
      let created: string
      try {
        created = await createConfirmed({
          workspaceId: generateId(),
          title,
          workerId: place.workerId,
          sectionId: sectionStore.getSectionForWorkspace(workspaceId) ?? sectionStore.getInProgressSection()?.id ?? '',
        }, current)
      }
      catch (err) {
        if (current())
          showWarnToast('No tab moved, because the Hub did not confirm the new workspace.', err)
        return undefined
      }
      const tileId = await creation.waitForFirstTile(created, current)
      if (!tileId || !current())
        return undefined

      const run: MoveRun = { from: workspaceId, to: created, tileId, current, tried: new Set(), moved: 0, stayed: 0, uncertain: false, lostLinks: 0 }
      const nextRoot = () => checkoutNodes(workspaceId, place.key).find(node =>
        !flattenTabNodes([node]).some(tab => run.tried.has(tabKey(tab))))
      for (let root = nextRoot(); root; root = nextRoot()) {
        const captured = getLayoutBridge()?.speculativeState()
        if (!captured || flattenTabNodes([root]).some((tab) => {
          const row = captured.tabs[tab.id]
          return row?.workspaceId !== workspaceId || row.tabType !== tab.type || row.tileId !== tab.tileId
        })) {
          stopBranch(root, run, false)
          continue
        }
        await moveNode(root, run, captured)
        if (!current())
          return undefined
      }
      const { moved, stayed, uncertain, lostLinks } = run
      const messages = []
      if (uncertain)
        messages.push('The Hub did not confirm every move or parent change. Check both workspaces.')
      if (stayed)
        messages.push(`${pluralize(stayed, 'tab')} did not move.`)
      if (lostLinks)
        messages.push(`Could not restore ${pluralize(lostLinks, 'parent link')}.`)
      if (messages.length)
        showWarnToast(messages.join(' '))
      else if (!moved)
        showWarnToast(NO_TAB_LEFT)
      if (after === 'open' || messages.length) {
        deps.focusTile(tileId, created)
        const first = view.forTile(tileId)[0]
        if (first)
          deps.selection.setActiveById(first.type, first.id)
        deps.selectWorkspace(created)
      }
      return !messages.length && moved > 0
        ? created
        : undefined
    }
    finally {
      running.delete(runKey)
    }
  }

  return { moveCheckout }
}
