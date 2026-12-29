import type { Setter } from 'solid-js'
import type { SidebarTabPlacementState } from './revealSidebarTab'
import type { PendingReason } from './workspaceTabTree.model'
import type { SidebarTabRevealRequest, Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred } from '~/test-support/async'
import { createManualFrames } from '~/test-support/manualFrames'
import { installControllableResizeObserver, triggerResizeObservers } from '~/test-support/resizeObserverStub'
import { isTabPlacementSettling, revealSidebarTab } from './revealSidebarTab'

const viewHeight = 100
const rowHeight = 20

interface Harness {
  scroller: HTMLElement
  row: HTMLElement
  placeRow: (top: number) => void
  setHeight: (height: number) => void
  setRequest: Setter<SidebarTabRevealRequest | undefined>
  setHasWorkspace: Setter<boolean>
  setIsCurrent: Setter<boolean>
  setPlacement: Setter<SidebarTabPlacementState>
  onHandled: ReturnType<typeof vi.fn<(revision: number) => void>>
}

let dispose: (() => void) | undefined
const originalResizeObserver = globalThis.ResizeObserver

function mount(opts: {
  top: number
  hasWorkspace?: boolean
  isCurrent?: boolean
  placement?: SidebarTabPlacementState
}): Harness {
  const scroller = document.createElement('div')
  const list = document.createElement('div')
  const row = document.createElement('div')
  list.append(row)
  scroller.append(list)
  document.body.append(scroller)

  let height = viewHeight
  let top = opts.top
  Object.defineProperty(scroller, 'clientHeight', {
    get: () => height,
  })
  scroller.getBoundingClientRect = () => new DOMRect(0, 0, 200, height)
  row.getBoundingClientRect = () => new DOMRect(0, top - scroller.scrollTop, 200, rowHeight)

  const [request, setRequest] = createSignal<SidebarTabRevealRequest | undefined>()
  const [hasWorkspace, setHasWorkspace] = createSignal(opts.hasWorkspace ?? true)
  const [isCurrent, setIsCurrent] = createSignal(opts.isCurrent ?? true)
  const [placement, setPlacement] = createSignal<SidebarTabPlacementState>(
    opts.placement ?? { key: 'dir:/wt', settling: false },
  )
  const onHandled = vi.fn<(revision: number) => void>((revision) => {
    setRequest(prev => (prev?.revision === revision
      ? undefined
      : prev))
  })

  dispose = createRoot((disposeRoot) => {
    revealSidebarTab({
      scroller: () => scroller,
      list: () => list,
      request,
      onHandled,
      hasWorkspace: () => hasWorkspace(),
      currentRow: () => row,
      isCurrent: () => isCurrent(),
      placement: () => placement(),
    })
    return disposeRoot
  })

  return {
    scroller,
    row,
    placeRow: (next) => { top = next },
    setHeight: (next) => { height = next },
    setRequest,
    setHasWorkspace,
    setIsCurrent,
    setPlacement,
    onHandled,
  }
}

const centered = (top: number) => top - (viewHeight - rowHeight) / 2

describe('revealSidebarTab', () => {
  beforeEach(installControllableResizeObserver)

  afterEach(() => {
    dispose?.()
    dispose = undefined
    document.body.replaceChildren()
    globalThis.ResizeObserver = originalResizeObserver
    vi.unstubAllGlobals()
  })

  it('centers an out-of-view tab row and marks the request handled once settled', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 500 })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 1 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(centered(500))
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(1)

    // Subsequent moves do not scroll after completion.
    h.placeRow(900)
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(centered(500))
  })

  it('does not move a scroller that already shows the tab row', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: viewHeight - rowHeight })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 1 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(0)
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('follows a settling worktree tab when its placement changes without resizing the list', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({
      top: 700,
      placement: { key: 'dir:/repo-worktrees/alpha', settling: true },
    })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 1 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(centered(700))
    expect(h.onHandled).not.toHaveBeenCalled()

    // Git status arrives: the tab moves from DirectoryPlace/PendingPlace to its
    // alphabetical CheckoutPlace at the top of the workspace, with the same total height.
    h.placeRow(40)
    h.setPlacement({ key: 'checkout:/repo-worktrees/alpha', settling: false })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(40 - (viewHeight - rowHeight) / 2)
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('follows layout resizes while settling and stops once settled', async () => {
    const h = mount({
      top: 300,
      placement: { key: 'pending', settling: true },
    })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '2:t1', revision: 3 })
    await triggerResizeObservers()
    expect(h.scroller.scrollTop).toBe(centered(300))
    expect(h.onHandled).not.toHaveBeenCalled()

    h.placeRow(650)
    await triggerResizeObservers()
    expect(h.scroller.scrollTop).toBe(centered(650))

    h.setPlacement({ key: 'checkout:/repo-wt', settling: false })
    await triggerResizeObservers()
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(3)
  })

  it('ignores synchronous focusin during the initiating dialog close and stops on later user input', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({
      top: 500,
      placement: { key: 'dir:/wt', settling: true },
    })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 1 })
    // Closing ChangeBranchDialog in the same flush can restore focus into the sidebar.
    h.row.dispatchEvent(new Event('focusin', { bubbles: true }))
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(centered(500))
    expect(h.onHandled).not.toHaveBeenCalled()

    // User input after the first frame cancels any pending follow-up scroll.
    h.row.dispatchEvent(new Event('wheel', { bubbles: true }))
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(1)
    h.scroller.scrollTop = 0
    h.placeRow(800)
    h.setPlacement({ key: 'checkout:/wt', settling: false })
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(0)
  })

  it.each([
    'wheel',
    'touchstart',
    'pointerdown',
    'keydown',
    'focusin',
  ])('stops at the first %s after the initial frame', (event) => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({
      top: 400,
      placement: { key: 'pending', settling: true },
    })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 2 })
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(centered(400))

    h.row.dispatchEvent(new Event(event, { bubbles: true }))
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(2)

    h.scroller.scrollTop = 0
    h.placeRow(800)
    h.setPlacement({ key: 'checkout:/wt', settling: false })
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(0)
  })

  it('cancels immediately when the active tab changes away', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({
      top: 500,
      placement: { key: 'dir:/wt', settling: true },
    })
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 4 })
    h.setIsCurrent(false)
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(0)
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(4)
  })

  it('ignores requests for workspaces owned by another section without marking handled', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 500, hasWorkspace: false })
    h.setRequest({ workspaceId: 'ws-other', tabKey: '1:a1', revision: 5 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(0)
    expect(h.onHandled).not.toHaveBeenCalled()
  })

  it('starts revealing once hasWorkspace flips true after the request arrives', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 500, hasWorkspace: false })
    h.setRequest({ workspaceId: 'ws-delayed', tabKey: '1:a1', revision: 8 })
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(0)
    expect(h.onHandled).not.toHaveBeenCalled()

    h.setHasWorkspace(true)
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(centered(500))
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(8)
  })

  it('waits for an expanding ancestor transition before finishing', async () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 300 })
    const expansion = deferred<void>()
    let running = true
    h.row.parentElement!.getAnimations = () => running
      ? [
          { transitionProperty: 'grid-template-rows', finished: expansion.promise } as unknown as CSSTransition,
        ]
      : []

    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 6 })
    frames.runFrames()
    expect(h.scroller.scrollTop).toBe(centered(300))
    expect(h.onHandled).not.toHaveBeenCalled()

    h.placeRow(650)
    running = false
    expansion.resolve()
    await Promise.resolve()
    await Promise.resolve()
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(centered(650))
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(6)
  })

  it('finishes without scrolling when the scroller is collapsed', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 500 })
    h.setHeight(0)
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 7 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(0)
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(7)
  })

  it('aligns the top of the row when the viewport is shorter than the row', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const h = mount({ top: 500 })
    h.setHeight(10)
    h.setRequest({ workspaceId: 'ws-1', tabKey: '1:a1', revision: 8 })
    frames.runFrames()

    expect(h.scroller.scrollTop).toBe(500)
    expect(h.onHandled).toHaveBeenCalledExactlyOnceWith(8)
  })
})

describe('isTabPlacementSettling', () => {
  const online: (workerId: string) => PendingReason = () => 'loading'
  const offline: (workerId: string) => PendingReason = () => 'offline'

  it('treats starting worktree agents and terminals without gitToplevel as settling', () => {
    const store = createRepoGitStore()
    const startingAgent: Tab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo-worktrees/feat',
      agentStatus: AgentStatus.STARTING,
    }
    const startingTerminal: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      status: TerminalStatus.STARTING,
    }
    const unhydratedTerminal: Tab = {
      type: TabType.TERMINAL,
      id: 't2',
      workspaceId: 'ws-1',
      workerId: 'w1',
    }

    expect(isTabPlacementSettling(startingAgent, store, online)).toBe(true)
    expect(isTabPlacementSettling(startingTerminal, store, online)).toBe(true)
    expect(isTabPlacementSettling(unhydratedTerminal, store, online)).toBe(true)
  })

  it('treats tabs as settled once gitToplevel arrives or startup finishes', () => {
    const store = createRepoGitStore()
    const resolvedAgent: Tab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo-worktrees/feat',
      gitToplevel: '/repo-worktrees/feat',
      agentStatus: AgentStatus.STARTING,
    }
    const activeNonGitAgent: Tab = {
      type: TabType.AGENT,
      id: 'a2',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/tmp/notes',
      agentStatus: AgentStatus.ACTIVE,
    }
    const readyNonGitTerminal: Tab = {
      type: TabType.TERMINAL,
      id: 't1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/tmp/notes',
      status: TerminalStatus.READY,
    }
    const scratchAgent: Tab = {
      type: TabType.AGENT,
      id: 'a3',
      workspaceId: 'ws-1',
      workerId: 'w1',
      scratchId: 'scratch-1',
      agentStatus: AgentStatus.STARTING,
    }

    expect(isTabPlacementSettling(resolvedAgent, store, online)).toBe(false)
    expect(isTabPlacementSettling(activeNonGitAgent, store, online)).toBe(false)
    expect(isTabPlacementSettling(readyNonGitTerminal, store, online)).toBe(false)
    expect(isTabPlacementSettling(scratchAgent, store, online)).toBe(false)

    // RepoGit store resolving the workingDir to a toplevel also settles placement.
    store.upsert(repoKey('w1', '/repo-worktrees/feat'), { workerId: 'w1', toplevel: '/repo-worktrees/feat', branch: 'feat' })
    const storeResolvedAgent: Tab = {
      type: TabType.AGENT,
      id: 'a4',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo-worktrees/feat',
      agentStatus: AgentStatus.STARTING,
    }
    expect(isTabPlacementSettling(storeResolvedAgent, store, online)).toBe(false)
  })

  it('follows a new worktree after startup until the Git probe places its checkout', () => {
    const store = createRepoGitStore()
    const location = { workspaceId: 'ws-1', workerId: 'w1', workingDir: '/repo-worktrees/feat' }
    const terminal: Tab = { ...location, type: TabType.TERMINAL, id: 't1', status: TerminalStatus.READY }
    const agent: Tab = { ...location, type: TabType.AGENT, id: 'a1', agentStatus: AgentStatus.ACTIVE }

    expect(isTabPlacementSettling(terminal, store, online, 'feat')).toBe(true)
    expect(isTabPlacementSettling(agent, store, online, 'feat')).toBe(true)
    expect(isTabPlacementSettling({ ...terminal, gitToplevel: location.workingDir }, store, online, 'feat')).toBe(true)
    expect(isTabPlacementSettling(terminal, store, offline, 'feat')).toBe(false)
    expect(isTabPlacementSettling({ ...terminal, status: TerminalStatus.EXITED }, store, online, 'feat')).toBe(false)
    expect(isTabPlacementSettling({ ...terminal, status: TerminalStatus.STARTUP_FAILED }, store, online, 'feat')).toBe(false)
    expect(isTabPlacementSettling({ ...agent, agentStatus: AgentStatus.STARTUP_FAILED }, store, online, 'feat')).toBe(false)
    expect(isTabPlacementSettling({ ...agent, agentStatus: AgentStatus.INACTIVE }, store, online, 'feat')).toBe(false)

    const key = repoKey('w1', location.workingDir)
    store.upsert(key, { workerId: 'w1', errorHint: 'Git could not inspect the worktree.' })
    expect(isTabPlacementSettling(terminal, store, online, 'feat')).toBe(false)
    expect(isTabPlacementSettling(agent, store, online, 'feat')).toBe(false)
    store.upsert(key, { errorHint: '' })
    expect(isTabPlacementSettling(terminal, store, online, 'feat')).toBe(true)
    store.upsert(key, {
      workerId: 'w1',
      toplevel: location.workingDir,
      branch: 'feat',
      isWorktree: true,
    })
    expect(isTabPlacementSettling(terminal, store, online, 'feat')).toBe(false)
    expect(isTabPlacementSettling(agent, store, online, 'feat')).toBe(false)
  })

  it('waits for a new branch when an enclosing or previous checkout is cached', () => {
    const store = createRepoGitStore()
    const tab: Tab = {
      type: TabType.AGENT,
      id: 'agent',
      workerId: 'w',
      workspaceId: 'ws',
      workingDir: '/repo/topic',
      agentStatus: AgentStatus.ACTIVE,
    }
    store.upsert(repoKey('w', '/repo'), { workerId: 'w', toplevel: '/repo', branch: 'main' })
    expect(isTabPlacementSettling(tab, store, online, 'feat')).toBe(true)
    const key = repoKey('w', '/repo/topic')
    store.upsert(key, { workerId: 'w', toplevel: '/repo/topic', branch: 'old', isWorktree: true })
    expect(isTabPlacementSettling(tab, store, online, 'feat')).toBe(true)
    store.upsert(key, { branch: 'feat' })
    expect(isTabPlacementSettling(tab, store, online, 'feat')).toBe(false)
  })

  it('finishes after a negative Git probe without a diagnostic', () => {
    const store = createRepoGitStore()
    const tab: Tab = {
      type: TabType.TERMINAL,
      id: 'terminal',
      workerId: 'w',
      workspaceId: 'ws',
      workingDir: '/topic',
      status: TerminalStatus.READY,
    }
    store.upsert(repoKey('w', '/topic'), { workerId: 'w', gitStatusSeen: true, errorHint: '' })
    expect(isTabPlacementSettling(tab, store, online, 'feat')).toBe(false)
  })

  it('does not wait when the tab worker is offline or disconnected', () => {
    const store = createRepoGitStore()
    const startingAgent: Tab = {
      type: TabType.AGENT,
      id: 'a1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      workingDir: '/repo-worktrees/feat',
      agentStatus: AgentStatus.STARTING,
    }
    expect(isTabPlacementSettling(startingAgent, store, offline)).toBe(false)
  })
})
