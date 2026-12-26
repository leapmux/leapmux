import type { useWorkspaceCreation, WorkspaceCreationRequest } from './useWorkspaceCreation'
import type { CheckoutPlace, TabNode } from '~/components/workspace/workspaceTabTree.model'
import type { FloatingWindowStoreType } from '~/stores/floatingWindow.store'
import type { createLayoutStore } from '~/stores/layout.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { createSectionStore } from '~/stores/section.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { workerGit } from '~/api/workerRpc'
import { showWarnToast } from '~/components/common/Toast'
import { buildTree, flattenTabNodes } from '~/components/workspace/workspaceTabTree.model'
import { pluralize } from '~/lib/plural'
import { generateId } from '~/lib/sync/id'
import { titleFromCheckout } from '~/lib/workspaceTitle'
import { isSubagentTab, tabKey } from '~/stores/tab.helpers'
import { commitMoveTab, setTabParent } from '~/stores/tabOps'
import { removeEmptyFloatingWindow } from './tileLifecycle'
import { isDefinitiveWorkspaceCreationError } from './useWorkspaceCreation'

interface CheckoutTabMoveDeps {
  creation: Pick<ReturnType<typeof useWorkspaceCreation>, 'createWorkspace' | 'waitForFirstTile'>
  sectionStore: ReturnType<typeof createSectionStore>
  view: TabView
  selection: TabSelectionStore
  repoGitStore: RepoGitStore
  layoutStore: ReturnType<typeof createLayoutStore>
  floatingWindowStore: FloatingWindowStoreType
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
  async function titleOf({ workerId, gitToplevel, branchName }: CheckoutPlace): Promise<string> {
    try {
      const { repoRoot, attachedBranch } = await workerGit.getGitInfo(workerId, { path: gitToplevel })
      // The base that the user chose for a review is no default. A repository without a default base has no default branch.
      const defaultBase = attachedBranch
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
    buildTree([...view.forWorkspace(workspaceId)], deps.repoGitStore, deps.layoutStore.tileOrderFor(workspaceId))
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
    readonly sourceTiles: Set<string>
    moved: number
    stayed: number
  }

  /** Move a tab and its children. A child whose parent cannot move stays with it. */
  async function moveNode(node: TabNode, run: MoveRun): Promise<void> {
    const tab = liveTab(node.tab, run.from)
    // The tab closed or left. Its children, which have no parent now, are roots of the next look.
    if (!tab)
      return
    if (tab.tileId)
      run.sourceTiles.add(tab.tileId)
    if ((await commitMoveTab(tab, run.tileId)).kind !== 'committed') {
      for (const stayed of flattenTabNodes([node])) {
        run.tried.add(tabKey(stayed))
        run.stayed++
      }
      return
    }
    run.tried.add(tabKey(tab))
    run.moved++
    for (const child of node.children) {
      await moveNode(child, run)
      const moved = liveTab(child.tab, run.to)
      // The move of the parent cleared this link, because the two were in two workspaces for a
      // moment. A subagent keeps its link, which its provider owns.
      if (moved && !isSubagentTab(moved))
        await setTabParent(moved, tab.id)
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
      const title = await titleOf(place)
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

      const run: MoveRun = { from: workspaceId, to: created, tileId, tried: new Set(), sourceTiles: new Set(), moved: 0, stayed: 0 }
      const nextRoot = () => checkoutNodes(workspaceId, place.key).find(node => !run.tried.has(tabKey(node.tab)))
      for (let root = nextRoot(); root; root = nextRoot()) {
        await moveNode(root, run)
        if (!current())
          return undefined
      }
      for (const sourceTile of run.sourceTiles)
        removeEmptyFloatingWindow(deps.layoutStore, deps.floatingWindowStore, view, sourceTile, workspaceId)
      const { moved, stayed } = run
      if (stayed > 0)
        showWarnToast(`${pluralize(stayed, 'tab')} did not move.`)
      else if (moved === 0)
        showWarnToast(NO_TAB_LEFT)
      if (after === 'open' || stayed > 0) {
        deps.focusTile(tileId, created)
        const first = view.forTile(tileId)[0]
        if (first)
          deps.selection.setActiveById(first.type, first.id)
        deps.selectWorkspace(created)
      }
      return stayed === 0 && moved > 0
        ? created
        : undefined
    }
    finally {
      running.delete(runKey)
    }
  }

  return { moveCheckout }
}
