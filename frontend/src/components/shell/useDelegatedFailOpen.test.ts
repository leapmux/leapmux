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
import { useDelegatedFailOpen, useDelegatedFailOpenAlerts } from './useDelegatedFailOpen'

function renderedTab(overrides: Partial<RenderedTab> & Pick<RenderedTab, 'tabId' | 'tabType'>): RenderedTab {
  return {
    workspaceId: 'ws-1',
    workerId: 'w-1',
    tileId: 'tile-1',
    position: 'n',
    parentTabId: '',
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
      useDelegatedFailOpenAlerts({
        renderedTabs: tabs,
        failOpenTabIds: monitor.failOpenTabIds,
        graceWaitingTabIds: monitor.graceWaitingTabIds,
        isWorkerOnline: () => true,
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: () => true,
        onFailOpenActivated,
      })
      return { monitor, activity, setRequests, setMeta, onFailOpenActivated }
    })

    try {
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.monitor.graceWaitingTabIds().has('child')).toBe(false)

      // Parent becomes IDLE -> enters 5s grace window.
      h.activity.apply('parent', AgentActivityState.IDLE)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.monitor.graceWaitingTabIds().has('child')).toBe(true)

      // Parent resumes WORKING before 5s -> grace resets, no fail-open.
      vi.advanceTimersByTime(4_000)
      h.activity.apply('parent', AgentActivityState.WORKING)
      vi.advanceTimersByTime(3_000)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      // Parent goes IDLE again -> requires full fresh 5s window.
      h.activity.apply('parent', AgentActivityState.IDLE)
      vi.advanceTimersByTime(4_900)
      expect(h.monitor.isFailOpen('child')).toBe(false)
      expect(h.onFailOpenActivated).not.toHaveBeenCalled()

      vi.advanceTimersByTime(100)
      expect(h.monitor.isFailOpen('child')).toBe(true)
      expect(h.onFailOpenActivated).toHaveBeenCalledTimes(1)
      expect(h.onFailOpenActivated).toHaveBeenCalledWith('child')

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

  it('fails open immediately on INACTIVE agent, EXITED terminal, or blocking startupPrompt, and stays supervising on WAITING_FOR_USER', () => {
    let dispose!: () => void
    const h = createRoot((d) => {
      dispose = d
      const [tabs] = createSignal<RenderedTab[]>([
        renderedTab({ tabId: 'parent-agent', tabType: TabType.AGENT }),
        renderedTab({ tabId: 'parent-term', tabType: TabType.TERMINAL }),
        renderedTab({
          tabId: 'child-a',
          tabType: TabType.AGENT,
          parentTabId: 'parent-agent',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
        renderedTab({
          tabId: 'child-t',
          tabType: TabType.AGENT,
          parentTabId: 'parent-term',
          attentionMode: TabAttentionMode.DELEGATED,
        }),
      ])
      const [meta, setMeta] = createStore<Record<string, TabMetadata>>({
        'parent-agent': { agentStatus: AgentStatus.ACTIVE },
        'parent-term': { terminalStatus: TerminalStatus.READY },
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
      // WAITING_FOR_USER parent and READY terminal keep supervising.
      expect(h.monitor.isFailOpen('child-a')).toBe(false)
      expect(h.monitor.isFailOpen('child-t')).toBe(false)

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
      h.setMeta('parent-term', { terminalStatus: TerminalStatus.EXITED })
      expect(h.monitor.isFailOpen('child-a')).toBe(true)
      expect(h.monitor.isFailOpen('child-t')).toBe(true)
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
      expect(h.monitor.graceWaitingTabIds().has('child')).toBe(true)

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
      useDelegatedFailOpenAlerts({
        renderedTabs: tabs,
        failOpenTabIds: monitor.failOpenTabIds,
        graceWaitingTabIds: monitor.graceWaitingTabIds,
        isWorkerOnline: () => true,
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
      expect(h.monitor.graceWaitingTabIds().has('c1')).toBe(true)
      expect(h.monitor.graceWaitingTabIds().has('c2')).toBe(true)

      // At t=5000ms, c1 fails open while c2 still has 2000ms remaining.
      vi.advanceTimersByTime(3_000)
      expect(h.monitor.isFailOpen('c1')).toBe(true)
      expect(h.monitor.isFailOpen('c2')).toBe(false)
      expect(h.monitor.graceWaitingTabIds().has('c2')).toBe(true)

      // At t=7000ms, c2 fails open on the rescheduled timer.
      vi.advanceTimersByTime(2_000)
      expect(h.monitor.isFailOpen('c2')).toBe(true)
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
      useDelegatedFailOpenAlerts({
        renderedTabs: tabs,
        failOpenTabIds: monitor.failOpenTabIds,
        graceWaitingTabIds: monitor.graceWaitingTabIds,
        isWorkerOnline: () => true,
        isLayoutBootstrapped: () => true,
        isWorkerBootstrapped: workerId => workerId === 'w-child' || parentBootstrapped(),
        onFailOpenActivated,
      })
      return { monitor, setParentBootstrapped, onFailOpenActivated }
    })

    try {
      // Child worker is bootstrapped, but online parent worker is not yet bootstrapped.
      expect(h.monitor.graceWaitingTabIds().has('child')).toBe(true)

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
})
