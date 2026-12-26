import type { ChatPaginationPolicyDeps } from './chatScrollPaginationPolicy'
import { createRenderEffect, createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { createChatPaginationPolicy } from './chatScrollPaginationPolicy'

function scrollElement(args: { scrollTop?: number, scrollHeight?: number, clientHeight?: number } = {}): HTMLDivElement {
  return {
    scrollTop: args.scrollTop ?? 0,
    scrollHeight: args.scrollHeight ?? 1_000,
    clientHeight: args.clientHeight ?? 200,
  } as HTMLDivElement
}

describe('createChatPaginationPolicy', () => {
  /**
   * A policy with a default for every dep: both sides have more history, no fetch runs,
   * nothing is staged, and the view is at both edges. `overrides` replace single deps.
   */
  function createTestPolicy(overrides: Partial<ChatPaginationPolicyDeps> = {}) {
    const loadOlder = vi.fn()
    const loadNewer = vi.fn()
    const policy = createChatPaginationPolicy({
      getEl: () => scrollElement(),
      hasOlder: () => true,
      fetchingOlder: () => false,
      hasNewer: () => true,
      fetchingNewer: () => false,
      geomVersion: () => 0,
      isAtTopEdge: () => true,
      isAtBottomEdge: () => true,
      onLoadOlder: loadOlder,
      onLoadNewer: loadNewer,
      isAtBottom: () => false,
      isFollowing: () => false,
      anchorAtViewportTop: () => null,
      bufferScreens: 3,
      stagedOlder: () => false,
      stagedNewer: () => false,
      awaitingFirstView: () => false,
      ...overrides,
    })
    return { policy, loadOlder, loadNewer }
  }

  it('loads older history only for explicit top intent', () => {
    createRoot((dispose) => {
      let atTop = false
      const { policy, loadOlder } = createTestPolicy({
        hasNewer: () => false,
        isAtTopEdge: () => atTop,
        isAtBottomEdge: () => false,
      })

      // Away from the top edge, the intent loads nothing, although older history exists.
      expect(policy.tryLoadOlderOnExplicitTopIntent()).toBe(false)
      expect(loadOlder).not.toHaveBeenCalled()

      atTop = true
      expect(policy.tryLoadOlderOnExplicitTopIntent()).toBe(true)
      expect(loadOlder).toHaveBeenCalledOnce()
      dispose()
    })
  })

  it('does not fetch an edge that is absent or already loading', () => {
    createRoot((dispose) => {
      const { policy, loadOlder, loadNewer } = createTestPolicy({
        hasOlder: () => false,
        fetchingNewer: () => true,
      })

      expect(policy.tryLoadOlderOnExplicitTopIntent()).toBe(false)
      expect(policy.tryLoadNewerOnExplicitBottomIntent()).toBe(false)
      expect(loadOlder).not.toHaveBeenCalled()
      expect(loadNewer).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('loads newer history only for explicit bottom intent', () => {
    createRoot((dispose) => {
      let atBottomEdge = false
      const { policy, loadNewer } = createTestPolicy({
        hasOlder: () => false,
        isAtTopEdge: () => false,
        isAtBottomEdge: () => atBottomEdge,
      })

      // Away from the bottom edge, the intent loads nothing, although newer history exists.
      expect(policy.tryLoadNewerOnExplicitBottomIntent()).toBe(false)
      expect(loadNewer).not.toHaveBeenCalled()

      atBottomEdge = true
      expect(policy.tryLoadNewerOnExplicitBottomIntent()).toBe(true)
      expect(loadNewer).toHaveBeenCalledOnce()
      expect(policy.bufferTargetPx()).toBe(600)
      dispose()
    })
  })

  it('updates stall state from reactive fetch state and live edge geometry', () => {
    createRoot((dispose) => {
      const [fetching, setFetching] = createSignal(false)
      const [geometry, setGeometry] = createSignal(0)
      let atTop = true
      const { policy } = createTestPolicy({
        fetchingOlder: fetching,
        hasNewer: () => false,
        geomVersion: geometry,
        isAtTopEdge: () => atTop,
        isAtBottomEdge: () => false,
      })

      expect(policy.stalledOlder()).toBe(false)
      setFetching(true)
      expect(policy.stalledOlder()).toBe(true)
      atTop = false
      setGeometry(value => value + 1)
      expect(policy.stalledOlder()).toBe(false)
      dispose()
    })
  })

  it('suppresses speculative older prefetch only at a scrollable live tail', () => {
    createRoot((dispose) => {
      let element = scrollElement({ scrollHeight: 1_000, clientHeight: 200 })
      const { policy } = createTestPolicy({
        getEl: () => element,
        hasNewer: () => false,
        isAtTopEdge: () => false,
        isAtBottom: () => true,
        isFollowing: () => true,
        anchorAtViewportTop: () => ({ id: 'm1', offsetWithinRow: 0 }),
      })

      expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(true)
      // A range of 2px cannot be scrolled: the page still needs older rows to become scrollable.
      element = scrollElement({ scrollHeight: 202, clientHeight: 200 })
      expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(false)
      dispose()
    })
  })

  it('suppresses older prefetch while follow mode owns an anchorable position', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        isAtTopEdge: () => false,
        isAtBottomEdge: () => false,
        isFollowing: () => true,
        anchorAtViewportTop: () => ({ id: 'm1', offsetWithinRow: 0 }),
      })

      expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(true)
      dispose()
    })
  })

  it('suppresses older prefetch on a short list while newer rows remain staged below', () => {
    createRoot((dispose) => {
      const [stagedNewer, setStagedNewer] = createSignal(true)
      const { policy } = createTestPolicy({
        getEl: () => scrollElement({ scrollHeight: 200, clientHeight: 400 }),
        isAtBottom: () => true,
        hasNewer: () => false,
        stagedNewer,
      })

      let runs = 0
      createRenderEffect(() => {
        policy.suppressOlderPrefetchAtLiveTail()
        runs += 1
      })
      expect(runs).toBe(1)
      expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(true)

      setStagedNewer(false)
      expect(runs).toBe(1)
      expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(false)
      dispose()
    })
  })

  it('loads no older page while rows are staged above', () => {
    createRoot((dispose) => {
      let staged = true
      const { policy, loadOlder } = createTestPolicy({
        stagedOlder: () => staged,
      })

      expect(policy.loadOlderMessages()).toBe(false)
      expect(policy.tryLoadOlderOnExplicitTopIntent()).toBe(false)
      expect(loadOlder).not.toHaveBeenCalled()

      staged = false
      expect(policy.loadOlderMessages()).toBe(true)
      expect(loadOlder).toHaveBeenCalledOnce()
      dispose()
    })
  })

  it('reports the staged top edge, and no stall, while rows are staged above a view at the top', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        stagedOlder: () => true,
      })

      expect(policy.atStagedTopEdge()).toBe(true)
      expect(policy.stalledOlder()).toBe(false)
      dispose()
    })
  })

  it('reports no staged top edge while no row is in the list', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        stagedOlder: () => true,
        awaitingFirstView: () => true,
      })

      expect(policy.atStagedTopEdge()).toBe(false)
      dispose()
    })
  })

  it('reports no staged top edge while the view is away from the top', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        stagedOlder: () => true,
        isAtTopEdge: () => false,
      })

      expect(policy.atStagedTopEdge()).toBe(false)
      dispose()
    })
  })

  it('reports the staged bottom edge, and loads no newer page, while rows are staged below', () => {
    createRoot((dispose) => {
      const { policy, loadNewer } = createTestPolicy({
        stagedNewer: () => true,
      })

      expect(policy.atStagedBottomEdge()).toBe(true)
      expect(policy.stalledNewer()).toBe(false)
      expect(policy.loadNewerMessages()).toBe(false)
      expect(policy.tryLoadNewerOnExplicitBottomIntent()).toBe(false)
      expect(loadNewer).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('reports no staged bottom edge for a follower', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        stagedNewer: () => true,
        isFollowing: () => true,
      })

      expect(policy.atStagedBottomEdge()).toBe(false)
      dispose()
    })
  })

  it('ends the staged top edge when the staged rows join, with no scroll event', () => {
    createRoot((dispose) => {
      const [staged, setStaged] = createSignal(true)
      const { policy } = createTestPolicy({ stagedOlder: staged })
      expect(policy.atStagedTopEdge()).toBe(true)

      // No change of the geometry version: the staged state alone runs the memo again.
      setStaged(false)

      expect(policy.atStagedTopEdge()).toBe(false)
      dispose()
    })
  })

  it('ends the staged bottom edge when the reader starts to follow, with no scroll event', () => {
    createRoot((dispose) => {
      const [following, setFollowing] = createSignal(false)
      const { policy } = createTestPolicy({
        stagedNewer: () => true,
        isFollowing: following,
      })
      expect(policy.atStagedBottomEdge()).toBe(true)

      // No change of the geometry version: follow mode alone runs the memo again.
      setFollowing(true)
      expect(policy.atStagedBottomEdge()).toBe(false)

      setFollowing(false)
      expect(policy.atStagedBottomEdge()).toBe(true)
      dispose()
    })
  })

  it('gives the caller of the live-tail suppression no dependency on follow mode', () => {
    const [following, setFollowing] = createSignal(false)
    const results: boolean[] = []
    // The root returns before the writes below: a write inside the root function would
    // wait for that function to return, and the effect would not run in between.
    const { policy, dispose } = createRoot((dispose) => {
      const { policy } = createTestPolicy({
        isFollowing: following,
        anchorAtViewportTop: () => ({ id: 'm1', offsetWithinRow: 0 }),
      })
      // The effect of the buffer filler calls the suppression. A change of follow mode
      // must not run that effect again: the filler fills for a move of the view.
      createRenderEffect(() => {
        results.push(policy.suppressOlderPrefetchAtLiveTail())
      })
      return { policy, dispose }
    })
    expect(results).toEqual([false])

    setFollowing(true)

    expect(results).toEqual([false])
    // A direct call still reads the current follow mode.
    expect(policy.suppressOlderPrefetchAtLiveTail()).toBe(true)
    dispose()
  })

  it('reports a stall for a fetch at the edge with no staged row', () => {
    createRoot((dispose) => {
      const { policy } = createTestPolicy({
        fetchingOlder: () => true,
      })

      expect(policy.stalledOlder()).toBe(true)
      expect(policy.atStagedTopEdge()).toBe(false)
      dispose()
    })
  })
})
