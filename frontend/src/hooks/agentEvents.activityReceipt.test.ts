import type { AgentSettledEventDetail } from '~/lib/agentSettledEvent'
import { clone } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { UserCrdtStateSchema } from '~/generated/proto/leapmux/v1/user_crdt_pb'
import { AgentSettleCause } from '~/generated/proto/leapmux/v1/watch_pb'
import { handleActivityChanged } from '~/hooks/agentEvents'
import { AGENT_SETTLED_EVENT } from '~/lib/agentSettledEvent'
import { getCRDTBridge } from '~/lib/crdt'
import { canNotifyOnTabCompletion } from '~/lib/crdt/tabHierarchy'
import { createAgentActivityStore } from '~/stores/agentActivity.store'
import { useClearChildCompletionNotifications } from '~/stores/tabMetadata.store'
import { inRoot } from '~/test-support/async'
import { installTestBridge } from '~/test-support/crdtBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'

const WORKSPACE_ID = 'settled-receipt-workspace'

function receiptStores(onAgentSettled: (agentId: string, toolUses?: number) => void) {
  const bridge = installTestBridge({ workspaceId: WORKSPACE_ID })
  const publisher = createCanonicalTabPublisher(bridge)
  const tabs = createTestTabStores(WORKSPACE_ID)
  for (const [index, id] of ['agent-1', 'agent-2'].entries()) {
    publisher.publish(TabType.AGENT, id, {
      position: `p${index + 1}`,
      workerId: 'worker-1',
    })
    tabs.metadata.patch(id, { agentStatus: AgentStatus.ACTIVE })
  }
  tabs.selection.setActiveById(TabType.AGENT, 'agent-1')
  return {
    bridge,
    publisher,
    view: tabs.view,
    metadata: tabs.metadata,
    selection: tabs.selection,
    getActiveWorkspaceId: () => WORKSPACE_ID,
    agentActivityStore: createAgentActivityStore(),
    onAgentSettled,
  }
}

describe('handleActivityChanged', () => {
  it('reports the settled edge after the state and sound callback update', () => {
    createRoot((dispose) => {
      const order: string[] = []
      const stores = receiptStores(() => order.push('sound'))
      const receipts: { detail: AgentSettledEventDetail, busy: boolean }[] = []
      const listener = (event: Event) => {
        order.push('receipt')
        const detail = (event as CustomEvent<AgentSettledEventDetail>).detail
        receipts.push({
          detail,
          busy: stores.agentActivityStore.isBusy(detail.agentId),
        })
      }
      window.addEventListener(AGENT_SETTLED_EVENT, listener)
      try {
        handleActivityChanged('agent-1', { state: AgentActivityState.WORKING }, stores)
        expect(receipts).toEqual([])
        handleActivityChanged('agent-1', { state: AgentActivityState.IDLE, numToolUses: 0 }, stores)
        expect(order).toEqual(['sound', 'receipt'])
        expect(receipts).toEqual([
          {
            detail: { agentId: 'agent-1', state: AgentActivityState.IDLE, numToolUses: 0 },
            busy: false,
          },
        ])
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, listener)
        dispose()
      }
    })
  })

  it('keeps an absent tool count separate from explicit zero', () => {
    createRoot((dispose) => {
      const stores = receiptStores(vi.fn())
      const receipts: AgentSettledEventDetail[] = []
      const listener = (event: Event) => receipts.push((event as CustomEvent<AgentSettledEventDetail>).detail)
      window.addEventListener(AGENT_SETTLED_EVENT, listener)
      try {
        handleActivityChanged('agent-1', { state: AgentActivityState.WORKING }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.IDLE }, stores)
        handleActivityChanged('agent-2', { state: AgentActivityState.WORKING }, stores)
        handleActivityChanged('agent-2', { state: AgentActivityState.IDLE, numToolUses: 0 }, stores)
        expect(receipts).toEqual([
          { agentId: 'agent-1', state: AgentActivityState.IDLE },
          { agentId: 'agent-2', state: AgentActivityState.IDLE, numToolUses: 0 },
        ])
        expect(Object.hasOwn(receipts[0] ?? {}, 'numToolUses')).toBe(false)
        expect(Object.hasOwn(receipts[1] ?? {}, 'numToolUses')).toBe(true)
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, listener)
        dispose()
      }
    })
  })

  it('reports waiting edges but excludes startup and repeated idle reports', () => {
    createRoot((dispose) => {
      const stores = receiptStores(vi.fn())
      const receipts: AgentSettledEventDetail[] = []
      const listener = (event: Event) => receipts.push((event as CustomEvent<AgentSettledEventDetail>).detail)
      window.addEventListener(AGENT_SETTLED_EVENT, listener)
      try {
        stores.metadata.patch('agent-1', { agentStatus: AgentStatus.STARTING })
        handleActivityChanged('agent-1', { state: AgentActivityState.IDLE }, stores)
        expect(receipts).toEqual([])
        stores.metadata.patch('agent-1', { agentStatus: AgentStatus.ACTIVE })
        handleActivityChanged('agent-1', { state: AgentActivityState.WORKING }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.WAITING_FOR_USER }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.WAITING_FOR_USER }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.WORKING }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.IDLE, numToolUses: 1 }, stores)
        handleActivityChanged('agent-1', { state: AgentActivityState.IDLE, numToolUses: 1 }, stores)
        expect(receipts).toEqual([
          { agentId: 'agent-1', state: AgentActivityState.WAITING_FOR_USER },
          { agentId: 'agent-1', state: AgentActivityState.IDLE, numToolUses: 1 },
        ])
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, listener)
        dispose()
      }
    })
  })

  it('withholds completions before canonical placement and for native transcripts', () => {
    createRoot((dispose) => {
      try {
        const onSettled = vi.fn()
        const stores = receiptStores(onSettled)
        const confirmed = clone(UserCrdtStateSchema, stores.bridge.pending.state.confirmedState)
        const background = confirmed.tabs['agent-2']!
        const tile = background.tileId
        delete background.tileId
        expect(canNotifyOnTabCompletion(confirmed, 'agent-2')).toBe(false)
        const gate = {
          ...stores,
          canNotifyOnCompletion: (agentId: string) => canNotifyOnTabCompletion(confirmed, agentId),
        }
        handleActivityChanged('agent-2', { state: AgentActivityState.WORKING }, gate)
        handleActivityChanged('agent-2', { state: AgentActivityState.IDLE, settleCause: AgentSettleCause.TURN_ENDED }, gate)
        expect(onSettled).not.toHaveBeenCalled()
        expect(stores.view.getAgentTab('agent-2')?.hasNotification).toBeFalsy()

        background.tileId = tile
        expect(canNotifyOnTabCompletion(confirmed, 'agent-2')).toBe(true)
        expect(stores.view.getAgentTab('agent-2')?.hasNotification).toBeFalsy()

        stores.publisher.publish(TabType.AGENT, 'native', { nativeRootAgentId: 'agent-1' })
        const live = {
          ...stores,
          canNotifyOnCompletion: (agentId: string) => canNotifyOnTabCompletion(stores.bridge.pending.state.confirmedState, agentId),
        }
        handleActivityChanged('native', { state: AgentActivityState.WORKING }, live)
        handleActivityChanged('native', { state: AgentActivityState.IDLE, settleCause: AgentSettleCause.TURN_ENDED }, live)
        expect(onSettled).not.toHaveBeenCalled()
        expect(stores.view.getAgentTab('native')?.hasNotification).toBeFalsy()
      }
      finally {
        dispose()
      }
    })
  })

  it('applies a concurrent attachment before settling and keeps child attention independent', () => {
    createRoot((dispose) => {
      try {
        const onSettled = vi.fn()
        const stores = receiptStores(onSettled)
        const live = {
          ...stores,
          canNotifyOnCompletion: (agentId: string) => canNotifyOnTabCompletion(stores.bridge.pending.state.confirmedState, agentId),
        }
        const childId = 'agent-2'
        handleActivityChanged(childId, { state: AgentActivityState.WORKING }, live)
        stores.publisher.presentation(TabType.AGENT, childId, { case: 'parentTabId', value: 'agent-1' })
        handleActivityChanged(childId, { state: AgentActivityState.IDLE, settleCause: AgentSettleCause.TURN_ENDED }, live)
        expect(stores.view.getAgentTab(childId)?.hasNotification).toBeFalsy()

        handleActivityChanged(childId, { state: AgentActivityState.WORKING }, live)
        handleActivityChanged(childId, { state: AgentActivityState.WAITING_FOR_USER, settleCause: AgentSettleCause.INPUT_REQUIRED }, live)
        expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('input')
        expect(stores.view.getAgentTab(childId)?.hasNotification).toBe(true)
        expect(onSettled).not.toHaveBeenCalled()

        stores.publisher.presentation(TabType.AGENT, childId, { case: 'parentTabId', value: '' })
        expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('input')
        expect(onSettled).not.toHaveBeenCalled()
        handleActivityChanged(childId, { state: AgentActivityState.WORKING }, live)
        handleActivityChanged(childId, { state: AgentActivityState.IDLE, numToolUses: 2, settleCause: AgentSettleCause.TURN_ENDED }, live)
        expect(onSettled).toHaveBeenCalledExactlyOnceWith(childId, 2)
        // Higher-severity unseen `input` event is not downgraded by `completed`.
        expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('input')
        expect(stores.view.getAgentTab(childId)?.hasNotification).toBe(true)
      }
      finally {
        dispose()
      }
    })
  })

  it('clears an unread completion on attachment while preserving process attention', async () => {
    await inRoot(async () => {
      const stores = receiptStores(vi.fn())
      useClearChildCompletionNotifications(() => {
        getCRDTBridge()?.speculativeState()
        return stores.bridge.pending.state.confirmedState
      }, stores.metadata)
      // Solid runs the initial effect after the root callback returns.
      await Promise.resolve()
      const childId = 'agent-2'
      const live = {
        ...stores,
        canNotifyOnCompletion: (agentId: string) => canNotifyOnTabCompletion(stores.bridge.pending.state.confirmedState, agentId),
      }
      handleActivityChanged(childId, { state: AgentActivityState.WORKING }, live)
      handleActivityChanged(childId, { state: AgentActivityState.IDLE, settleCause: AgentSettleCause.TURN_ENDED }, live)
      expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('completed')
      handleActivityChanged(childId, { state: AgentActivityState.WORKING }, live)
      handleActivityChanged(childId, { state: AgentActivityState.IDLE, settleCause: AgentSettleCause.PROCESS_EXIT }, live)
      expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('exit')

      stores.publisher.presentation(TabType.AGENT, childId, { case: 'parentTabId', value: 'agent-1' })
      expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('exit')
      stores.publisher.presentation(TabType.AGENT, childId, { case: 'parentTabId', value: '' })
      expect(stores.metadata.get(childId)?.attentionEvent?.kind).toBe('exit')
      expect(stores.view.getAgentTab(childId)?.hasNotification).toBe(true)
    })
  })

  it('reports no receipt when the synchronous sound callback fails', () => {
    createRoot((dispose) => {
      const stores = receiptStores(() => {
        throw new Error('The sound callback failed.')
      })
      const listener = vi.fn()
      window.addEventListener(AGENT_SETTLED_EVENT, listener)
      try {
        handleActivityChanged('agent-1', { state: AgentActivityState.WORKING }, stores)
        expect(() => handleActivityChanged('agent-1', { state: AgentActivityState.IDLE }, stores)).toThrow('The sound callback failed.')
        expect(listener).not.toHaveBeenCalled()
      }
      finally {
        window.removeEventListener(AGENT_SETTLED_EVENT, listener)
        dispose()
      }
    })
  })
})
