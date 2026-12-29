import type { AgentMessageStores } from './agentEvents'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, expectTypeOf, it, vi } from 'vitest'
import { AgentChatMessageSchema, AgentProvider, AgentStatusChangeSchema, AvailableOptionGroupSchema, ContentCompression, MessageSource, PermissionPresetKind, PermissionPresetSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { AgentOptionGroupsChangedSchema } from '~/generated/proto/leapmux/v1/watch_pb'
import { createLoadingSignal } from '~/hooks/createLoadingSignal'
import { parseMessageContent } from '~/lib/messageParser'
import { clearSettingsLabelCache, getCachedSettingsLabel } from '~/lib/settingsLabelCache'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { addTestTab, installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { applyNotificationMetadata, handleAgentInactive, handleAgentMessage, handleAgentOptionGroupsChanged, handleAgentSessionInfo, handleResultDivider, wireRateLimitUpdateFromSessionInfo } from './agentEvents'
import { clearOfflineAgentState } from './useWorkspaceConnection'
import '~/components/chat/providers'

function compactionStores(): AgentMessageStores & { controlStore: ReturnType<typeof createControlStore> } {
  installTestLayoutBridge({ workspaceId: 'compaction-workspace', rootTileId: 'compaction-tile' })
  const tabs = createTestTabStores('compaction-workspace')
  return {
    agentSessionStore: createAgentSessionStore(),
    chatStore: createChatStore(),
    controlStore: createControlStore(),
    view: tabs.view,
    metadata: tabs.metadata,
    visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
    getActiveWorkspaceId: () => 'compaction-workspace',
  }
}

function compactionMessage(content: unknown) {
  return create(AgentChatMessageSchema, {
    id: 'message',
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify(content)),
    contentCompression: ContentCompression.NONE,
    agentProvider: AgentProvider.CLAUDE_CODE,
    seq: 1n,
  })
}

describe('wireRateLimitUpdateFromSessionInfo calendar resets', () => {
  it('decodes optional labels and valid dates while retaining zero usage', () => {
    expect(wireRateLimitUpdateFromSessionInfo({
      rate_limits: {
        mode: 'replace',
        values: {
          credit: { label: 'Plan — Credits', resets_on: '2024-02-29', utilization: 0 },
          malformed: { label: 42, resets_on: '2026-02-29' },
        },
      },
    })).toEqual({
      mode: 'replace',
      values: {
        credit: { label: 'Plan — Credits', resetsOn: '2024-02-29', utilization: 0 },
        malformed: {},
      },
    })
  })
})

describe('handleAgentSessionInfo compaction', () => {
  it('sets and clears the live compaction', () => {
    createRoot((dispose) => {
      const stores = compactionStores()
      const receive = (compaction: unknown) => handleAgentSessionInfo('a', parseMessageContent(compactionMessage({
        type: 'agent_session_info',
        info: { compaction },
      })), stores)
      expect(receive({ trigger: 'auto', extra: 'ignored' })).toBe(true)
      expect(stores.chatStore.getLiveCompaction('a')).toEqual({ trigger: 'auto' })
      receive({})
      expect(stores.chatStore.getLiveCompaction('a')).toEqual({})
      for (const value of [false, 'invalid', 0, []]) {
        receive(value)
        expect(stores.chatStore.getLiveCompaction('a')).toEqual({})
      }
      receive(null)
      expect(stores.chatStore.getLiveCompaction('a')).toBeUndefined()
      dispose()
    })
  })

  it('keeps the live compaction at a live turn-end divider', () => {
    createRoot((dispose) => {
      const stores = compactionStores()
      stores.chatStore.setLiveCompaction('a', { trigger: 'auto' })
      const message = compactionMessage({ type: 'result', subtype: 'success' })
      handleResultDivider('a', message, parseMessageContent(message), stores, 'live')
      expect(stores.chatStore.getLiveCompaction('a')).toEqual({ trigger: 'auto' })
      dispose()
    })
  })

  it.each([
    'inactive',
    'offline',
    'removed',
    'context-cleared',
  ] as const)('clears the compaction when the agent is %s', (reason) => {
    createRoot((dispose) => {
      const stores = compactionStores()
      stores.chatStore.setLiveCompaction('a', {})
      if (reason === 'inactive') {
        handleAgentInactive('a', create(AgentStatusChangeSchema), 'live', stores)
      }
      else if (reason === 'offline') {
        clearOfflineAgentState('a', stores)
      }
      else if (reason === 'removed') {
        stores.chatStore.forgetAgent('a')
      }
      else {
        const message = compactionMessage({ type: 'context_cleared' })
        applyNotificationMetadata('a', message, parseMessageContent(message), stores, 'live')
      }
      expect(stores.chatStore.getLiveCompaction('a')).toBeUndefined()
      dispose()
    })
  })

  it('ignores transcript-only live state', () => {
    createRoot((dispose) => {
      const stores = compactionStores()
      const parsed = parseMessageContent(compactionMessage({
        type: 'agent_session_info',
        info: { compaction: {} },
      }))
      handleAgentSessionInfo('a', parsed, stores, { phase: 'live' }, true)
      expect(stores.chatStore.getLiveCompaction('a')).toBeUndefined()
      dispose()
    })
  })
})

describe('handleAgentOptionGroupsChanged', () => {
  it('applies optionGroups, permissionPresets, pendingPermissionPreset, label cache, and live catalog epoch', () => {
    clearSettingsLabelCache()
    createRoot((dispose) => {
      const harness = installTestLayoutBridge({ workspaceId: 'og-ws' })
      const tabs = createTestTabStores('og-ws')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      tabs.metadata.patch('a1', {
        agentProvider: AgentProvider.CLAUDE_CODE,
        optionValues: { model: 'optimistic-model', effort: 'low' },
      })
      const settingsLoading = createLoadingSignal()
      settingsLoading.start('a1', ['model'])

      const epochBefore = tabs.metadata.liveCatalogEpoch('a1')
      const groups = [
        create(AvailableOptionGroupSchema, {
          id: 'model',
          label: 'Model',
          currentValue: 'claude-sonnet-4-6',
          options: [
            { id: 'claude-sonnet-4-6', name: 'Sonnet 4.6' },
          ],
        }),
        create(AvailableOptionGroupSchema, {
          id: 'effort',
          label: 'Effort',
          currentValue: 'high',
          options: [
            { id: 'high', name: 'High' },
          ],
        }),
      ]
      const presets = [
        create(PermissionPresetSchema, {
          kind: PermissionPresetKind.BYPASS,
          options: { permissionMode: 'bypassPermissions' },
        }),
      ]
      handleAgentOptionGroupsChanged(
        'a1',
        create(AgentOptionGroupsChangedSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          optionGroups: groups,
          permissionPresets: presets,
          pendingPermissionPreset: PermissionPresetKind.BYPASS,
        }),
        { view: tabs.view, metadata: tabs.metadata },
        settingsLoading,
      )

      const updated = tabs.view.getAgentTab('a1')
      expect(updated?.optionGroups).toHaveLength(2)
      // Pending axis retains optimistic value; non-pending axis takes server value.
      expect(updated?.optionValues).toEqual({ model: 'optimistic-model', effort: 'high' })
      expect(updated?.permissionPresets).toEqual(presets)
      expect(tabs.metadata.get('a1')?.pendingPermissionPreset).toBe(PermissionPresetKind.BYPASS)
      expect(tabs.metadata.liveCatalogEpoch('a1')).toBeGreaterThan(epochBefore)
      expect(getCachedSettingsLabel(AgentProvider.CLAUDE_CODE, 'model', 'claude-sonnet-4-6')).toBe('Sonnet 4.6')
      expect(settingsLoading.isPending('a1')).toBe(true)

      // Clearing pendingPermissionPreset with no pending axes invokes settingsLoading.stop() and clears the field.
      settingsLoading.stop('a1')
      const stopSpy = vi.spyOn(settingsLoading, 'stop')
      handleAgentOptionGroupsChanged(
        'a1',
        create(AgentOptionGroupsChangedSchema, {
          optionGroups: groups,
          permissionPresets: presets,
        }),
        { view: tabs.view, metadata: tabs.metadata },
        settingsLoading,
      )
      expect(tabs.metadata.get('a1')?.pendingPermissionPreset).toBeNull()
      expect(stopSpy).toHaveBeenCalledOnce()

      dispose()
    })
  })

  // After a reload, this event can arrive before the private stream gives the tab its provider.
  it('keeps the display names when the provider of the tab is not known yet', () => {
    clearSettingsLabelCache()
    createRoot((dispose) => {
      const harness = installTestLayoutBridge({ workspaceId: 'og-early' })
      const tabs = createTestTabStores('og-early')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      expect(tabs.view.getAgentTab('a1')?.agentProvider).toBeUndefined()

      handleAgentOptionGroupsChanged(
        'a1',
        create(AgentOptionGroupsChangedSchema, {
          agentProvider: AgentProvider.GITHUB_COPILOT,
          optionGroups: [
            create(AvailableOptionGroupSchema, {
              id: 'permissionMode',
              options: [
                { id: 'assisted', name: 'Assisted' },
              ],
            }),
          ],
        }),
        { view: tabs.view, metadata: tabs.metadata },
        createLoadingSignal(),
      )

      expect(getCachedSettingsLabel(AgentProvider.GITHUB_COPILOT, 'permissionMode', 'assisted')).toBe('Assisted')
      dispose()
    })
  })

  it('ignores an empty event when no pending permission preset exists', () => {
    createRoot((dispose) => {
      const harness = installTestLayoutBridge({ workspaceId: 'og-empty' })
      const tabs = createTestTabStores('og-empty')
      addTestTab({
        type: TabType.AGENT,
        id: 'a1',
        tileId: harness.rootTileId,
        position: '1',
        workerId: 'w1',
      })
      const settingsLoading = createLoadingSignal()
      settingsLoading.start()
      const epochBefore = tabs.metadata.liveCatalogEpoch('a1')
      handleAgentOptionGroupsChanged(
        'a1',
        create(AgentOptionGroupsChangedSchema, {}),
        { view: tabs.view, metadata: tabs.metadata },
        settingsLoading,
      )
      expect(tabs.metadata.liveCatalogEpoch('a1')).toBe(epochBefore)
      expect(settingsLoading.loading()).toBe(true)
      dispose()
    })
  })
})

describe('handleAgentMessage', () => {
  it('requires a replay ID and the catch-up phase for landed pages', () => {
    type Message = Parameters<typeof handleAgentMessage>
    type Page<Phase, Id> = [string, Message[1], AgentMessageStores, Phase, Id, 'landed-page']
    expectTypeOf<Page<'catchingUp', bigint>>().toExtend<Message>()
    expectTypeOf<Page<'live', bigint>>().not.toExtend<Message>()
    expectTypeOf<Page<'catchingUp', undefined>>().not.toExtend<Message>()
  })

  it('checks display visibility for a selected tab before deciding to trim', () => {
    createRoot((dispose) => {
      const stores = compactionStores()
      const tileId = 'compaction-tile'
      addTestTab({ id: 'a', type: TabType.AGENT, tileId, workerId: 'w' })
      const visibleKeyForTile = vi.fn(() => null)
      handleAgentMessage('a', compactionMessage({ type: 'result' }), { ...stores, visibleKeyForTile }, 'live')
      expect(visibleKeyForTile).toHaveBeenCalledWith(tileId)
      dispose()
    })
  })
})
