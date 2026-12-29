import type { Accessor } from 'solid-js'
import type { PendingReason } from './workspaceTabTree.model'
import type { RepoGitStore } from '~/stores/repoGit'
import type { SidebarTabRevealRequest, Tab } from '~/stores/tab.types'
import { createEffect, onCleanup } from 'solid-js'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createRafCoalescer } from '~/lib/rafCoalesce'
import { repoGitView, repoKey } from '~/stores/repoGit'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { createSidebarScrollReveal } from './revealWorkspaceRow'
import { isPendingCandidateTab } from './workspaceTabTree.model'

export interface SidebarTabPlacementState {
  /** Fingerprint of the tab's place in the tree. A change triggers another reveal check. */
  key: string
  /** True while startup can still move the tab into a different sidebar group (such as a new worktree). */
  settling: boolean
}

export interface SidebarTabRevealOptions {
  /** The box that scrolls the list. */
  scroller: Accessor<HTMLElement | undefined>
  list: Accessor<HTMLElement | undefined>
  /** Pending reveal request for a newly activated tab. */
  request: () => SidebarTabRevealRequest | undefined
  /** Clear the request once revealed or cancelled. */
  onHandled: (revision: number) => void
  /** Whether this section owns `workspaceId`. Other sections ignore the request. */
  hasWorkspace: (workspaceId: string) => boolean
  /** The visible row representing the active tab (the tab row, or its collapsed ancestor). */
  currentRow: () => HTMLElement | undefined
  /** Whether the requested tab is still the active tab of the active workspace. */
  isCurrent: (request: SidebarTabRevealRequest) => boolean
  /** Reactive placement state of the requested tab. */
  placement: (request: SidebarTabRevealRequest) => SidebarTabPlacementState
}

/**
 * Whether `tab` can still move between sidebar groups while its startup completes.
 *
 * A tab created with a new worktree starts without git metadata: an agent first
 * lands in a directory group and a terminal in a pending group. Once the Worker
 * finishes `git worktree add` and broadcasts git status, the tab moves into its
 * alphabetical checkout group, which can sit far outside the viewport.
 */
export function isTabPlacementSettling(
  tab: Tab,
  store: RepoGitStore,
  resolvePendingReason?: (workerId: string) => PendingReason,
  expectedWorktreeBranch?: string,
): boolean {
  if (tab.workerId && resolvePendingReason && resolvePendingReason(tab.workerId) !== 'loading')
    return false
  // Startup can finish before the Worker publishes the Git probe. Even
  // the toplevel alone cannot place a new branch in alphabetical order.
  if (expectedWorktreeBranch) {
    if (isTerminalTab(tab) && (tab.status === TerminalStatus.EXITED || tab.status === TerminalStatus.STARTUP_FAILED))
      return false
    if (isAgentTab(tab) && (tab.agentStatus === AgentStatus.INACTIVE || tab.agentStatus === AgentStatus.STARTUP_FAILED))
      return false
    if (!tab.workerId || !tab.workingDir)
      return true
    // The normal view can borrow a parent checkout. Only the new
    // checkout can confirm its branch and final position.
    const git = store.get(repoKey(tab.workerId, tab.workingDir))
    if (git?.errorHint || (git?.gitStatusSeen && !git.toplevel))
      return false
    return git?.toplevel !== tab.workingDir || git.branch !== expectedWorktreeBranch
  }
  if (tab.gitToplevel || repoGitView(tab, store).toplevel)
    return false
  if (isAgentTab(tab)) {
    if (tab.scratchId && tab.workerId)
      return false
    return tab.agentStatus === undefined || tab.agentStatus === AgentStatus.STARTING
  }
  if (isTerminalTab(tab))
    return tab.status === undefined || tab.status === TerminalStatus.STARTING
  return isPendingCandidateTab(tab)
}

/**
 * Scroll the sidebar list so a newly created tab row is visible, matching how
 * `TabBar` reveals a newly selected tab in the tab strip.
 *
 * Unlike `revealWorkspaceRow` (explicit Locate commands), this opens no
 * collapsed group, takes no focus, and adds no highlight cue.
 *
 * While the tab's placement is still settling (for example, while a new
 * worktree runs `git worktree add`), this watches both layout resizes and
 * placement-key changes so moving from a directory or pending group into a
 * checkout group re-centers the row even when the list's total height does not
 * change. Any user input in the list or tab switch stops it immediately.
 */
export function revealSidebarTab(options: SidebarTabRevealOptions): void {
  createEffect(() => {
    const request = options.request()
    const scroller = options.scroller()
    const list = options.list()
    if (!request || !scroller || !list || !options.hasWorkspace(request.workspaceId))
      return

    let settling = true
    let reveal: ReturnType<typeof createSidebarScrollReveal> | undefined
    const revealFrame = createRafCoalescer<void>(() => reveal?.runReveal())
    // Defer takeover listener attachment to the first reveal frame so closing an
    // initiating modal dialog (such as Change Branch / Create Worktree) that
    // restores focus to its sidebar trigger inside the same flush does not cancel
    // the reveal before it runs.
    reveal = createSidebarScrollReveal({
      scroller,
      list,
      currentRow: options.currentRow,
      shouldContinue: () => options.isCurrent(request),
      isSettled: () => !settling,
      deferTakeoverListeners: true,
      onFinish: () => {
        revealFrame.abort()
        options.onHandled(request.revision)
      },
    })

    createEffect(() => {
      if (reveal.isDisposed())
        return
      if (!options.isCurrent(request)) {
        reveal.finish()
        return
      }
      const state = options.placement(request)
      settling = state.settling
      void state.key
      revealFrame.push(undefined)
    })

    onCleanup(() => {
      revealFrame.abort()
      reveal.teardown()
    })
  })
}
