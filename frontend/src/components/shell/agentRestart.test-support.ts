import type { LayoutTab } from '~/lib/layout/state'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { onTestFinished, vi } from 'vitest'
import { AgentInputProcessRecoverySchema, AgentInputQueueSnapshotSchema, AgentProvider, AgentRestartConfirmationSchema, AgentStatus, RestartAgentResponseSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { GatewayRestartReceiptSchema, GatewayRestartService } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { createAgentInputRecoveryOperations } from './agentInputRecoveryOperations'
import { createAgentRestart } from './agentRestart'

export function recoveryFor(id: string) {
  return create(AgentInputProcessRecoverySchema, {
    agentProvider: AgentProvider.CODEX,
    processInstanceId: `instance-${id}`,
    outputGeneration: 1n,
    agentSessionId: `session-${id}`,
  })
}

export function observation(id: string, provider = AgentProvider.CODEX) {
  return create(AgentRestartConfirmationSchema, {
    agentId: id,
    agentProvider: provider,
    processInstanceId: `instance-${id}`,
    outputGeneration: 1n,
    agentSessionId: `session-${id}`,
    sessionLifetimeId: `lifetime-${id}`,
  })
}

export function success(provider = AgentProvider.CODEX, pausedChildIds: string[] = [], identityPending = false) {
  return create(RestartAgentResponseSchema, {
    result: {
      case: 'restarted',
      value: {
        activeStatus: { status: AgentStatus.ACTIVE, agentProvider: provider },
        identityPending,
        pausedChildIds,
      },
    },
  })
}

export function receipt(worker: string, ids: string[], instance = worker, cleanup = true) {
  const value = create(GatewayRestartReceiptSchema, {
    reviewId: `review-${worker}`,
    instanceKey: instance.repeat(32),
    service: cleanup ? GatewayRestartService.SYSTEMD_USER : GatewayRestartService.LAUNCH_AGENT,
    hasSharedCleanup: cleanup,
    profiles: [
      { label: 'default', agentIds: ids },
      { label: 'ops' },
    ],
  })
  return {
    result: { case: 'reviewed' as const, value },
  }
}

export function restartFixture(provider = AgentProvider.CODEX, label?: string) {
  return createRoot((dispose) => {
    const initial: AgentTab[] = ['a', 'a', 'a', 'b', 'b', 'c'].map((workerId, index) => ({
      type: TabType.AGENT,
      id: String(index),
      workerId,
      tileId: 'tile',
      workspaceId: `ws-${index}`,
      agentProvider: provider,
      title: `Tab ${index}`,
      parentTabId: '',
      agentStatus: AgentStatus.ACTIVE,
      supportsAgentRestart: provider !== AgentProvider.HERMES,
    }))
    const [tabs, update] = createSignal(initial)
    const [owner, setOwner] = createSignal(true)
    const [online, setOnline] = createSignal(true)
    const [writable, setWritable] = createSignal(true)
    const [blocked, setBlocked] = createSignal(false)
    const [focused, setFocused] = createSignal('0')
    const [historyWindowed, setHistoryWindowed] = createSignal(false)
    const [pendingMove, setPendingMove] = createSignal(false)
    const account = new AbortController()
    const view = {
      all: tabs,
      getAgentTab: (id: string) => tabs().find(t => t.id === id),
    }
    const patch = (id: string, next: Partial<AgentTab>) => update(all => all.map(t => t.id === id
      ? {
          ...t,
          ...next,
        }
      : t))
    const records = (): LayoutTab[] => tabs().map(t => ({
      tabId: t.id,
      tabType: t.type,
      workspaceId: t.workspaceId,
      workerId: t.workerId!,
      parentTabId: t.parentTabId ?? '',
      tileId: t.tileId!,
      position: t.position ?? t.id,
      pinned: Boolean(t.pinned),
      nativeRootAgentId: t.nativeRootAgentId ?? '',
      attentionMode: 1,
      createdRev: 0n,
      parentRev: 0n,
    }))
    const queues = createAgentInputQueueStore()
    for (const id of ['0', '1', '3']) {
      queues.apply(id, create(AgentInputQueueSnapshotSchema, {
        revision: 1n,
        processRecovery: recoveryFor(id),
      }))
    }
    const workerName = (id: string) => label ?? `Worker ${id}`
    const recovery = createAgentInputRecoveryOperations({ view, store: queues, workerName })
    const reveal = vi.fn()
    const restart = createAgentRestart({
      account: () => ({ userId: 'owner', signal: account.signal }),
      view,
      queues,
      recovery,
      workerName,
      focused,
      startupBannerVisible: (id: string) => focused() === id && !historyWindowed(),
      reveal,
      layoutState: () => ({
        tabs: Object.fromEntries(records().map(r => [
          r.tabId,
          pendingMove() && r.tabId === '0'
            ? { ...r, tileId: 'missing' }
            : r,
        ])),
      }),
      renderedTabs: records,
      writable,
      online: id => id !== 'offline' && online(),
      owned: id => id !== 'unknown' && owner(),
      blocked,
      workspaceName: id => id,
    })
    account.signal.addEventListener('abort', restart.reset)
    onTestFinished(() => {
      restart.reset()
      dispose()
    })
    const action = (id = '0') => restart.actionFor(view.getAgentTab(id)!)
    const open = (kind: 'login' | 'process' | 'gateway' = 'process') => {
      if (kind === 'login')
        restart.requestLoginRecovery('0', recoveryFor('0'))
      else
        action()?.run()
      return restart.review()!
    }
    return {
      restart,
      tabs,
      update,
      queues,
      recovery,
      patch,
      action,
      open,
      account,
      reveal,
      setOwner,
      setOnline,
      setBlocked,
      setWritable,
      setFocused,
      historyWindowed,
      setHistoryWindowed,
      setPendingMove,
    }
  })
}
