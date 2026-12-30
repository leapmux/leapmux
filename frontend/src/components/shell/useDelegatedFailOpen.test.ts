import type { RenderedTab } from '~/lib/layout/project'
import type { TabMetadata } from '~/stores/tabMetadata.store'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { createStore } from 'solid-js/store'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentStartupPromptSchema, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { createWorkerStreamStatusStore } from '~/stores/workerStreamStatus.store'
import { useDelegatedFailOpen } from './useDelegatedFailOpen'

function renderedTab(overrides: Partial<RenderedTab> & Pick<RenderedTab, 'tabId' | 'tabType'>): RenderedTab {
  return {
    workspaceId: 'ws-1',
    workerId: 'w-1',
    tileId: 'tile-1',
    position: 'n',
    pinned: false,
    parentTabId: '',
    createdRev: 0n,
    parentRev: 0n,
    attentionMode: TabAttentionMode.NORMAL,
    ...overrides,
  }
}

describe('useDelegatedFailOpen', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('makes no alert for a prompt that a snooze hides, and one for the next escalation after the snooze', () => {
    const activity = createAgentActivityStore()
    activity.seedPublished('parent', AgentActivityState.WORKING)
    const onFailOpenActivated = vi.fn()
    let snoozed = true
    const { dispose, monitor } = createRoot((dispose) => {
      const monitor = useDelegatedFailOpen({
        renderedTabs: () => [
          renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
          renderedTab({ tabId: 'child', tabType: TabType.AGENT, parentTabId: 'parent', attentionMode: TabAttentionMode.DELEGATED }),
        ],
        metadata: { get: () => ({ agentStatus: AgentStatus.ACTIVE }) },
        getControlRequests: id => id === 'child' ? [{ id: 'req-1' }] : [],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
      })
      monitor.useAlerts({ isLayoutBootstrapped: () => true, isWorkerBootstrapped: () => true, isSnoozed: id => id === 'child' && snoozed, onFailOpenActivated })
      return { dispose, monitor }
    })
    const escalate = () => {
      activity.apply('parent', AgentActivityState.WORKING)
      activity.apply('parent', AgentActivityState.IDLE)
      vi.advanceTimersByTime(5_000)
      expect(monitor.isFailOpen('child')).toBe(true)
    }
    try {
      escalate()
      expect(onFailOpenActivated).not.toHaveBeenCalled()
      snoozed = false
      escalate()
      expect(onFailOpenActivated).toHaveBeenCalledExactlyOnceWith('child')
    }
    finally {
      dispose()
    }
  })

  it('fails open after 5s continuous IDLE grace, cancels when parent returns to WORKING, and triggers alert once', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const [requests, setRequests] = createSignal<Record<string, unknown[]>>({
        child: [{ id: 'req-1' }],
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.WORKING)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: id => requests()[id] ?? [],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, activity, setRequests, setMeta, onFailOpenActivated }
    })

    try {
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)

      // Parent becomes IDLE -> enters 5s grace window.
      h.activity.apply('parent', AgentActivityState.IDLE)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      // Parent resumes WORKING before 5s -> grace resets, no fail-open.
      vi.advanceTimersByTime(4_000)
      h.activity.apply('parent', AgentActivityState.WORKING)
      vi.advanceTimersByTime(3_000)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // Parent goes IDLE again -> requires full fresh 5s window.
      h.activity.apply('parent', AgentActivityState.IDLE)
      vi.advanceTimersByTime(4_999)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(vi.getTimerCount()).toBe(0)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child')

      // Active fail-open deactivates immediately when parent resumes WORKING.
      h.activity.apply('parent', AgentActivityState.WORKING)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)

      // A subsequent IDLE cycle requires a fresh 5s grace window and fires the alert again.
      h.activity.apply('parent', AgentActivityState.IDLE)
      vi.advanceTimersByTime(4_999)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(2)

      // Clearing requests deactivates fail-open immediately.
      h.setRequests({})
      expect(h.monitor.isFailOpen('child')).toBe(false)

      // Unrelated metadata mutation keeps no stale timer active.
      h.setMeta('parent', { agentStatus: AgentStatus.ACTIVE })
    }
    finally {
      dispose()
    }
  })

  it('waits a full 5s grace window after STARTING with seeded IDLE transitions to ACTIVE + IDLE', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.STARTING },
      })
      const activity = createAgentActivityStore()
      // Mirrors useWorkerPrivateStreams seeding IDLE while an agent is still STARTING.
      activity.seedPublished('parent', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, setMeta, onFailOpenActivated }
    })

    try {
      // Spending 6s in STARTING with seeded IDLE must not start or poison the grace clock.
      vi.advanceTimersByTime(6_000)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // Transitioning to ACTIVE + IDLE begins a full 5,000ms grace window from now.
      h.setMeta('parent', { agentStatus: AgentStatus.ACTIVE })
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(4_999)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child')
    }
    finally {
      dispose()
    }
  })

  it('fails open immediately on INACTIVE agent, EXITED terminal, or blocking startupPrompt, and stays quiet past 10s on WAITING_FOR_USER and READY or STARTING terminals', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent-agent', tabType: TabType.AGENT }),
        renderedTab({ tabId: 'parent-term-ready', tabType: TabType.TERMINAL }),
        renderedTab({ tabId: 'parent-term-starting', tabType: TabType.TERMINAL }),
        renderedTab({
          tabId: 'child-a',
          tabType: TabType.AGENT,
          parentTabId: 'parent-agent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-t-ready',
          tabType: TabType.AGENT,
          parentTabId: 'parent-term-ready',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-t-starting',
          tabType: TabType.AGENT,
          parentTabId: 'parent-term-starting',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        'parent-agent': { agentStatus: AgentStatus.ACTIVE },
        'parent-term-ready': { terminalStatus: TerminalStatus.READY },
        'parent-term-starting': { terminalStatus: TerminalStatus.STARTING },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent-agent', AgentActivityState.WAITING_FOR_USER)

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      return { monitor, setMeta }
    })

    try {
      // WAITING_FOR_USER agent and READY/STARTING terminals stay supervising past 10s.
      vi.advanceTimersByTime(10_000)
      expect(h.monitor.isFailOpen('child-a')).toBe(false)
      expect(h.monitor.isFailOpen('child-t-ready')).toBe(false)
      expect(h.monitor.isFailOpen('child-t-starting')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)

      // STARTING with blocking startupPrompt fails open immediately.
      h.setMeta('parent-agent', {
        agentStatus: AgentStatus.STARTING,
        startupPrompt: create(AgentStartupPromptSchema, { title: 'Confirm' }),
      })
      expect(h.monitor.isFailOpen('child-a')).toBe(true)

      // STARTING without prompt returns to supervising.
      h.setMeta('parent-agent', { agentStatus: AgentStatus.STARTING, startupPrompt: null })
      expect(h.monitor.isFailOpen('child-a')).toBe(false)

      // INACTIVE agent and EXITED terminal fail open at 0ms.
      h.setMeta('parent-agent', { agentStatus: AgentStatus.INACTIVE })
      h.setMeta('parent-term-ready', { terminalStatus: TerminalStatus.EXITED })
      expect(h.monitor.isFailOpen('child-a')).toBe(true)
      expect(h.monitor.isFailOpen('child-t-ready')).toBe(true)
    }
    finally {
      dispose()
    }
  })

  it('fails open an offline Worker after 5s grace, preserves grace timing across onSubscribed, and deactivates on reconnect', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT, workerId: 'w-parent' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workerId: 'w-child',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const [parentOnline, setParentOnline] = createSignal(true)
      const [parentStreamReady, setParentStreamReady] = createSignal(true)
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.WORKING)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: id => id !== 'w-parent' || parentOnline(),
        isWorkerStreamReady: id => id !== 'w-parent' || parentStreamReady(),
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: id => id !== 'w-parent' || parentStreamReady(),
        onFailOpenActivated,
      })
      return { monitor, setMeta, setParentOnline, setParentStreamReady, activity, onFailOpenActivated }
    })

    try {
      expect(h.monitor.isFailOpen('child')).toBe(false)

      // Parent Worker goes offline with synthetic INACTIVE -> quiet at 4,999ms, active at 5,000ms.
      h.setParentOnline(false)
      h.setParentStreamReady(false)
      h.setMeta('parent', { agentStatus: AgentStatus.INACTIVE })
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(4_999)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(vi.getTimerCount()).toBe(0)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child')

      // Reconnecting parent Worker deactivates fail-open immediately.
      h.setMeta('parent', { agentStatus: AgentStatus.ACTIVE })
      h.activity.seedPublished('parent', AgentActivityState.WORKING)
      h.setParentOnline(true)
      h.setParentStreamReady(true)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)

      // Second disconnect where onSubscribed flips workerOnline=true at 2,000ms while streamReady stays false:
      // graceSinceByParent is preserved so fail-open activates at 5,000ms total (not 7,000ms).
      h.setParentOnline(false)
      h.setParentStreamReady(false)
      h.setMeta('parent', { agentStatus: AgentStatus.INACTIVE })
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(2_000)
      h.setParentOnline(true)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      vi.advanceTimersByTime(2_999)
      expect(h.monitor.isFailOpen('child')).toBe(false)

      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)

      // Completing bootstrap deactivates fail-open immediately.
      h.setMeta('parent', { agentStatus: AgentStatus.ACTIVE })
      h.activity.seedPublished('parent', AgentActivityState.WORKING)
      h.setParentStreamReady(true)
      expect(h.monitor.isFailOpen('child')).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('keeps an offline or reconnecting Worker in grace rather than flashing immediate fail-open on synthetic INACTIVE', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT, workerId: 'w-1' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workerId: 'w-1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.INACTIVE },
      })
      const [workerOnline, setWorkerOnline] = createSignal(false)
      const [streamReady, setStreamReady] = createSignal(false)
      const activity = createAgentActivityStore()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: () => workerOnline(),
        isWorkerStreamReady: () => streamReady(),
      })
      return { monitor, setMeta, setWorkerOnline, setStreamReady, activity }
    })

    try {
      // Offline Worker -> grace, not immediate fail-open.
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      // Reconnect flips workerOnline=true while streamReady is still false -> stays in grace.
      vi.advanceTimersByTime(2_000)
      h.setWorkerOnline(true)
      expect(h.monitor.isFailOpen('child')).toBe(false)

      // Bootstrap restores ACTIVE + WORKING and streamReady=true before 5s -> never fails open.
      h.setMeta('parent', { agentStatus: AgentStatus.ACTIVE })
      h.activity.seedPublished('parent', AgentActivityState.WORKING)
      h.setStreamReady(true)
      vi.advanceTimersByTime(10_000)
      expect(h.monitor.isFailOpen('child')).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('suppresses phantom doorbell alerts for pre-existing grace or immediate fail-open tabs across bootstrap', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent-idle', tabType: TabType.AGENT, workerId: 'w-1' }),
        renderedTab({ tabId: 'parent-dead', tabType: TabType.AGENT, workerId: 'w-1' }),
        renderedTab({
          tabId: 'child-grace',
          tabType: TabType.AGENT,
          workerId: 'w-1',
          parentTabId: 'parent-idle',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-dead',
          tabType: TabType.AGENT,
          workerId: 'w-1',
          parentTabId: 'parent-dead',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        'parent-idle': { agentStatus: AgentStatus.ACTIVE },
        'parent-dead': { agentStatus: AgentStatus.INACTIVE },
      })
      const [requests, setRequests] = createSignal<Record<string, unknown[]>>({
        'child-grace': [{ id: 'r1' }],
        'child-dead': [{ id: 'r2' }],
      })
      const [layoutBootstrapped, setLayoutBootstrapped] = createSignal(false)
      const [workerBootstrapped, setWorkerBootstrapped] = createSignal(false)
      const activity = createAgentActivityStore()
      activity.seedPublished('parent-idle', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: id => requests()[id] ?? [],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: layoutBootstrapped,
        isWorkerBootstrapped: () => workerBootstrapped(),
        onFailOpenActivated,
      })
      return { monitor, setRequests, setLayoutBootstrapped, setWorkerBootstrapped, onFailOpenActivated }
    })

    try {
      // Finish bootstrap at t=100ms while child-grace is still in grace and child-dead is already fail-open.
      vi.advanceTimersByTime(100)
      h.setLayoutBootstrapped(true)
      h.setWorkerBootstrapped(true)
      expect(h.monitor.isFailOpen('child-dead')).toBe(true)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // Grace expires at t=5000ms: child-grace enters fail-open for UI, but does NOT play phantom sound.
      vi.advanceTimersByTime(4_900)
      expect(h.monitor.isFailOpen('child-grace')).toBe(true)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // Once requests clear and a fresh request arrives post-bootstrap, fail-open DOES alert.
      h.setRequests({})
      expect(h.monitor.isFailOpen('child-grace')).toBe(false)
      h.setRequests({ 'child-grace': [{ id: 'r3' }] })
      expect(h.monitor.isFailOpen('child-grace')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child-grace')
    }
    finally {
      dispose()
    }
  })

  it('fails open immediately when parent disappears or is absent, and excludes native subagents', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs, setTabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child-with-parent',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-no-parent',
          tabType: TabType.AGENT,
          parentTabId: '',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'native-sub',
          tabType: TabType.AGENT,
          nativeRootAgentId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.WORKING)

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      return { monitor, setTabs }
    })

    try {
      expect(h.monitor.isFailOpen('child-with-parent')).toBe(false)
      expect(h.monitor.isFailOpen('child-no-parent')).toBe(true)
      expect(h.monitor.isFailOpen('native-sub')).toBe(false)

      // Removing the parent tab from renderedTabs fails open the delegated child at 0ms.
      h.setTabs(prev => prev.filter(t => t.tabId !== 'parent'))
      expect(h.monitor.isFailOpen('child-with-parent')).toBe(true)
      expect(h.monitor.isFailOpen('native-sub')).toBe(false)
    }
    finally {
      dispose()
    }
  })

  it('reschedules grace timers independently across staggered IDLE parents', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'p1', tabType: TabType.AGENT }),
        renderedTab({ tabId: 'p2', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'c1',
          tabType: TabType.AGENT,
          parentTabId: 'p1',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'c2',
          tabType: TabType.AGENT,
          parentTabId: 'p2',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        p1: { agentStatus: AgentStatus.ACTIVE },
        p2: { agentStatus: AgentStatus.ACTIVE },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('p1', AgentActivityState.IDLE)
      activity.seedPublished('p2', AgentActivityState.WORKING)

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      return { monitor, activity }
    })

    try {
      // p1 entered grace at t=0; p2 enters grace at t=2000ms.
      vi.advanceTimersByTime(2_000)
      h.activity.apply('p2', AgentActivityState.IDLE)
      expect(h.monitor.isFailOpen('c1')).toBe(false)
      expect(h.monitor.isFailOpen('c2')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      // At t=5000ms, c1 fails open while c2 still has 2000ms remaining.
      vi.advanceTimersByTime(3_000)
      expect(h.monitor.isFailOpen('c1')).toBe(true)
      expect(h.monitor.isFailOpen('c2')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      // At t=7000ms, c2 fails open on the rescheduled timer.
      vi.advanceTimersByTime(2_000)
      expect(h.monitor.isFailOpen('c2')).toBe(true)
      expect(vi.getTimerCount()).toBe(0)
    }
    finally {
      dispose()
    }
  })

  it('suppresses phantom fail-open alerts while a cross-Worker online parent is still bootstrapping', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT, workerId: 'w-parent' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workerId: 'w-child',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const [parentBootstrapped, setParentBootstrapped] = createSignal(false)
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: workerId => workerId === 'w-child' || parentBootstrapped(),
        onFailOpenActivated,
      })
      return { monitor, setParentBootstrapped, onFailOpenActivated }
    })

    try {
      // Child worker is bootstrapped, but online parent worker is not yet bootstrapped.
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)

      // Parent worker finishes bootstrapping at t=100ms, then grace expires at t=5000ms.
      vi.advanceTimersByTime(100)
      h.setParentBootstrapped(true)
      vi.advanceTimersByTime(4_900)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('suppresses phantom fail-open alerts for an offline-Worker parent present during bootstrap', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent-offline', tabType: TabType.AGENT, workerId: 'w-offline' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workerId: 'w-child',
          parentTabId: 'parent-offline',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        'parent-offline': { agentStatus: AgentStatus.INACTIVE },
      })
      const [requests, setRequests] = createSignal<Record<string, unknown[]>>({
        child: [{ id: 'r1' }],
      })
      const [layoutBootstrapped, setLayoutBootstrapped] = createSignal(false)
      const [childBootstrapped, setChildBootstrapped] = createSignal(false)
      const activity = createAgentActivityStore()
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: id => requests()[id] ?? [],
        agentActivityStore: activity,
        isWorkerOnline: id => id !== 'w-offline',
        isWorkerStreamReady: id => id !== 'w-offline',
      })
      monitor.useAlerts({
        isLayoutBootstrapped: layoutBootstrapped,
        isWorkerBootstrapped: id => id === 'w-child' && childBootstrapped(),
        onFailOpenActivated,
      })
      return { monitor, setRequests, setLayoutBootstrapped, setChildBootstrapped, onFailOpenActivated }
    })

    try {
      expect(vi.getTimerCount()).toBe(1)
      expect(h.monitor.isFailOpen('child')).toBe(false)

      // Layout and child worker finish bootstrapping at t=100ms while parent worker stays offline.
      vi.advanceTimersByTime(100)
      h.setLayoutBootstrapped(true)
      h.setChildBootstrapped(true)

      vi.advanceTimersByTime(4_899)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // At t=5,000ms, child surfaces in fail-open without firing a phantom alert.
      vi.advanceTimersByTime(1)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // After requests clear, a fresh post-bootstrap request fires onFailOpenActivated normally.
      h.setRequests({})
      expect(h.monitor.isFailOpen('child')).toBe(false)
      h.setRequests({ child: [{ id: 'r2' }] })
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child')
    }
    finally {
      dispose()
    }
  })

  it('never fails open for MUTED tabs or DELEGATED tabs without live control requests', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent-dead', tabType: TabType.AGENT }),
        renderedTab({ tabId: 'parent-idle', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child-muted-dead',
          tabType: TabType.AGENT,
          parentTabId: 'parent-dead',
          attentionMode: TabAttentionMode.MUTED,
        }),
        renderedTab({
          tabId: 'child-muted-idle',
          tabType: TabType.AGENT,
          parentTabId: 'parent-idle',
          attentionMode: TabAttentionMode.MUTED,
        }),
        renderedTab({
          tabId: 'child-delegated-empty-dead',
          tabType: TabType.AGENT,
          parentTabId: 'parent-dead',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-delegated-empty-idle',
          tabType: TabType.AGENT,
          parentTabId: 'parent-idle',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        'parent-dead': { agentStatus: AgentStatus.INACTIVE },
        'parent-idle': { agentStatus: AgentStatus.ACTIVE },
      })
      const requests: Record<string, unknown[]> = {
        'child-muted-dead': [{ id: 'r1' }],
        'child-muted-idle': [{ id: 'r2' }],
      }
      const activity = createAgentActivityStore()
      activity.seedPublished('parent-idle', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: id => requests[id] ?? [],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, onFailOpenActivated }
    })

    try {
      vi.advanceTimersByTime(10_000)
      expect(h.monitor.isFailOpen('child-muted-dead')).toBe(false)
      expect(h.monitor.isFailOpen('child-muted-idle')).toBe(false)
      expect(h.monitor.isFailOpen('child-delegated-empty-dead')).toBe(false)
      expect(h.monitor.isFailOpen('child-delegated-empty-idle')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()
      expect(vi.getTimerCount()).toBe(0)
    }
    finally {
      dispose()
    }
  })

  it('clears pending grace timers on disposal', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, onFailOpenActivated }
    })

    expect(h.monitor.isFailOpen('child')).toBe(false)
    expect(vi.getTimerCount()).toBe(1)

    dispose()
    expect(vi.getTimerCount()).toBe(0)

    vi.advanceTimersByTime(10_000)
    expect(h.onFailOpenActivated).not.toHaveBeenCalled()
  })

  it('excludes archived workspaces from fail-open monitoring and alerts', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT, workspaceId: 'ws-archived' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workspaceId: 'ws-archived',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.INACTIVE },
      })
      const activity = createAgentActivityStore()
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
        isWorkspaceArchived: wsId => wsId === 'ws-archived',
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, onFailOpenActivated }
    })

    try {
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(0)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })

  it('does not subscribe fail-open alert effect to reactive signals read inside onFailOpenActivated', () => {
    let dispose!: () => void
    const [externalSignal, setExternalSignal] = createSignal(0)
    const onFailOpenActivated = vi.fn(() => {
      externalSignal()
    })
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.WORKING)
      let alertEffectRuns = 0
      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => {
          alertEffectRuns++
          return true
        },
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { setMeta, getAlertEffectRuns: () => alertEffectRuns }
    })

    try {
      h.setMeta('parent', { agentStatus: AgentStatus.INACTIVE })
      expect(onFailOpenActivated).toHaveBeenCalledExactlyOnceWith('child')
      const runsBefore = h.getAlertEffectRuns()
      setExternalSignal(1)
      expect(h.getAlertEffectRuns()).toBe(runsBefore)
    }
    finally {
      dispose()
    }
  })

  it('does not re-run the alert effect when unrelated NORMAL tabs change while fail-open is active', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs, setTabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.INACTIVE },
      })
      const activity = createAgentActivityStore()
      const onFailOpenActivated = vi.fn()
      let alertEffectRuns = 0

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: () => true,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => {
          alertEffectRuns++
          return true
        },
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { setTabs, onFailOpenActivated, getAlertEffectRuns: () => alertEffectRuns }
    })

    try {
      expect(h.onFailOpenActivated).toHaveBeenCalledExactlyOnceWith('child')
      const runsBefore = h.getAlertEffectRuns()
      h.setTabs(prev => [
        ...prev,
        renderedTab({ tabId: 'unrelated-normal', tabType: TabType.AGENT, tileId: 'tile-2' }),
      ])
      expect(h.getAlertEffectRuns()).toBe(runsBefore)
    }
    finally {
      dispose()
    }
  })

  it('still fires onFailOpenActivated when a bootstrapped Worker reconnects mid-grace', () => {
    let dispose!: () => void
    const streamStatus = createWorkerStreamStatusStore()
    streamStatus.setStatus('w-1', 'ready')
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent', tabType: TabType.AGENT, workerId: 'w-1' }),
        renderedTab({
          tabId: 'child',
          tabType: TabType.AGENT,
          workerId: 'w-1',
          parentTabId: 'parent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta] = createStore<Record<string, TabMetadata>>({
        parent: { agentStatus: AgentStatus.ACTIVE },
      })
      const activity = createAgentActivityStore()
      activity.seedPublished('parent', AgentActivityState.IDLE)
      const onFailOpenActivated = vi.fn()

      const monitor = useDelegatedFailOpen({
        renderedTabs: tabs,
        metadata: { get: id => meta[id] },
        getControlRequests: () => [{ id: 'req-1' }],
        agentActivityStore: activity,
        isWorkerOnline: () => true,
        isWorkerStreamReady: streamStatus.isReady,
      })
      monitor.useAlerts({
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: streamStatus.hasBootstrapped,
        onFailOpenActivated,
      })
      return { monitor, onFailOpenActivated }
    })

    try {
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(vi.getTimerCount()).toBe(1)
      // Worker starts reconnecting during the 5s grace window; monotonic hasBootstrapped remains true.
      vi.advanceTimersByTime(2_000)
      streamStatus.setStatus('w-1', 'connecting')
      expect(streamStatus.isReady('w-1')).toBe(false)
      expect(streamStatus.hasBootstrapped('w-1')).toBe(true)

      streamStatus.setStatus('w-1', 'ready')
      vi.advanceTimersByTime(3_000)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledExactlyOnceWith('child')
    }
    finally {
      dispose()
    }
  })
})
