import type { Accessor } from 'solid-js'
import type { PendingReason } from './workspaceTabTree.model'
import type { RepoGitStore } from '~/stores/repoGit'
import type { SidebarTabRevealRequest, Tab } from '~/stores/tab.types'
import { createEffect, onCleanup, untrack } from 'solid-js'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { repoGitView } from '~/stores/repoGit'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { centerUnlessVisible, expansionsAbove, sidebarTakeoverEvents } from './revealWorkspaceRow'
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
): boolean {
  if (tab.workerId && resolvePendingReason && resolvePendingReason(tab.workerId) !== 'loading')
    return false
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
    if (!request || !scroller || !list || !untrack(() => options.hasWorkspace(request.workspaceId)))
      return

    let disposed = false
    let frame: number | undefined
    let takeoverAttached = false
    let settling = true
    let observer: ReturnType<typeof createRafResizeObserver>

    const cancelFrame = () => {
      if (frame !== undefined) {
        cancelAnimationFrame(frame)
        frame = undefined
      }
    }
    const finish = () => {
      if (disposed)
        return
      disposed = true
      cancelFrame()
      observer?.disconnect()
      if (takeoverAttached) {
        takeoverAttached = false
        for (const event of sidebarTakeoverEvents)
          scroller.removeEventListener(event, finish, { capture: true })
      }
      options.onHandled(request.revision)
    }

    const runReveal = () => {
      if (disposed)
        return
      if (!untrack(() => options.isCurrent(request))) {
        finish()
        return
      }
      // Attach takeover listeners on the first animation frame rather than
      // synchronously during the request flush: closing an initiating modal
      // dialog (such as Change Branch / Create Worktree) can restore focus to
      // its sidebar trigger inside the same flush, which would emit `focusin`
      // on `scroller` before the reveal runs.
      if (!takeoverAttached) {
        takeoverAttached = true
        for (const event of sidebarTakeoverEvents)
          scroller.addEventListener(event, finish, { capture: true, passive: true })
      }
      const row = untrack(options.currentRow)
      if (row && scroller.clientHeight > 0) {
        centerUnlessVisible(scroller, row)
        const expansions = expansionsAbove(row)
        if (expansions.length) {
          void Promise.allSettled(expansions).then(runReveal)
          return
        }
      }
      if (!settling)
        finish()
    }

    const scheduleReveal = () => {
      if (disposed || frame !== undefined)
        return
      frame = requestAnimationFrame(() => {
        frame = undefined
        runReveal()
      })
    }

    observer = createRafResizeObserver(runReveal)
    observer?.observe(scroller)
    observer?.observe(list)

    createEffect(() => {
      if (disposed)
        return
      if (!options.isCurrent(request)) {
        finish()
        return
      }
      const state = options.placement(request)
      settling = state.settling
      void state.key
      scheduleReveal()
    })

    onCleanup(() => {
      disposed = true
      cancelFrame()
      observer?.disconnect()
      if (takeoverAttached) {
        takeoverAttached = false
        for (const event of sidebarTakeoverEvents)
          scroller.removeEventListener(event, finish, { capture: true })
      }
    })
  })
}
