import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { AgentChatMessageSchema, AgentProvider, ContentCompression, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { applyNotificationMetadata, handleResultDivider } from '~/hooks/agentEvents'
import { parseMessageContent } from '~/lib/messageParser'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import '~/components/chat/providers'

describe('stored supplemental usage', () => {
  it.each([AgentProvider.PI, AgentProvider.ZCODE])('restores provider %s usage through the shared message resolver', (provider) => {
    createRoot((dispose) => {
      installTestLayoutBridge({ workspaceId: 'supplemental-usage' })
      const tabs = createTestTabStores('supplemental-usage')
      const stores = {
        ...tabs,
        visibleKeyForTile: () => null,
        agentSessionStore: createAgentSessionStore(),
        chatStore: createChatStore(),
        getActiveWorkspaceId: () => 'supplemental-usage',
      }
      const id = `supplemental-usage-${provider}`
      const type = provider === AgentProvider.PI
        ? 'agent_end'
        : 'turn.completed'
      const original = ` {"type":"${type}","payload":{},"messages":[],"total_cost_usd":"provider value"} `
      const message = create(AgentChatMessageSchema, {
        id,
        agentProvider: provider,
        source: MessageSource.AGENT,
        content: new TextEncoder().encode(original),
        contentCompression: ContentCompression.NONE,
        supplementalContent: new TextEncoder().encode(JSON.stringify({
          metadata: {
            total_cost_usd: 0,
            context_usage: { input_tokens: 12, context_window: 1000 },
          },
        })),
        supplementalContentCompression: ContentCompression.NONE,
      })
      const parsed = parseMessageContent(message)
      applyNotificationMetadata(id, message, parsed, stores, 'catchingUp')
      expect(stores.agentSessionStore.getInfo(id).totalCostUsd).toBe(0)
      expect(stores.agentSessionStore.getInfo(id).contextUsage).toMatchObject({ inputTokens: 12, contextWindow: 1000 })
      expect(new TextDecoder().decode(message.content)).toBe(original)
      expect(parsed.parentObject?.total_cost_usd).toBe('provider value')
      dispose()
    })
  })
})

describe('the cost of a result', () => {
  it.each([
    // Qoder bills in credits and writes this constant into every result.
    [
      'a cost that is only a constant',
      AgentProvider.QODER,
      0,
      undefined,
    ],
    [
      'a cost',
      AgentProvider.CLAUDE_CODE,
      0.0244,
      0.0244,
    ],
    [
      'a real cost of zero',
      AgentProvider.CLAUDE_CODE,
      0,
      0,
    ],
  ])('reads %s', (_, provider, stated, shown) => {
    createRoot((dispose) => {
      installTestLayoutBridge({ workspaceId: 'result-cost' })
      const stores = {
        ...createTestTabStores('result-cost'),
        visibleKeyForTile: () => null,
        agentSessionStore: createAgentSessionStore(),
        chatStore: createChatStore(),
        getActiveWorkspaceId: () => 'result-cost',
      }
      const message = create(AgentChatMessageSchema, {
        id: 'result',
        agentProvider: provider,
        source: MessageSource.AGENT,
        content: new TextEncoder().encode(JSON.stringify({ type: 'result', subtype: 'success', total_cost_usd: stated })),
        contentCompression: ContentCompression.NONE,
      })
      const parsed = parseMessageContent(message)
      const cost = () => stores.agentSessionStore.getInfo('agent').totalCostUsd
      applyNotificationMetadata('agent', message, parsed, stores, 'catchingUp')
      expect(cost()).toBe(shown)
      handleResultDivider('agent', message, parsed, stores, 'live')
      expect(cost()).toBe(shown)
      dispose()
    })
  })
})
