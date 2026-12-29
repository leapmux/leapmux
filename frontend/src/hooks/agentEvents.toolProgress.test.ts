import type { AgentControlRequest, AgentStatusChange } from '~/generated/proto/leapmux/v1/agent_pb'
import type { MessageSpanIdentity } from '~/lib/messageSpan'
/// <reference types="vitest/globals" />
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentChatMessageSchema, AgentProvider, ContentCompression, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { applyNotificationMetadata, dropFinishedToolProgress, handleAgentInactive, handleAgentMessage, handleAgentSessionInfo, handleResultDivider, wireRunningToolToUpdate } from '~/hooks/agentEvents'
import { parseMessageContent } from '~/lib/messageParser'
import { createAgentSessionStore } from '~/stores/agentSession.store'
import { createChatStore } from '~/stores/chat.store'
import { createControlStore } from '~/stores/control.store'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import '~/components/chat/providers'

const RETRY_WIRE = {
  attempt: 2,
  max_retries: 5,
  retry_delay_ms: 4000,
  error_status: 529,
  error_category: 'overloaded',
}
const RETRY = {
  attempt: 2,
  maxRetries: 5,
  retryDelayMs: 4000,
  errorStatus: 529,
  errorCategory: 'overloaded',
}

/** The provider session every span below belongs to, unless a case states another. */
const SESSION = 'sess-1'

function span(spanId: string, agentSessionId: string = SESSION): MessageSpanIdentity {
  return { spanId, agentSessionId }
}

function agentMessage(content: unknown, overrides: Partial<{ spanId: string, agentSessionId: string, source: MessageSource, agentProvider: AgentProvider, completion: MessageCompletion }> = {}) {
  return create(AgentChatMessageSchema, {
    id: 'm1',
    source: overrides.source ?? MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify(content)),
    contentCompression: ContentCompression.NONE,
    seq: 1n,
    agentProvider: overrides.agentProvider ?? AgentProvider.CLAUDE_CODE,
    spanId: overrides.spanId ?? '',
    agentSessionId: overrides.agentSessionId ?? SESSION,
    completion: overrides.completion ?? MessageCompletion.UNSPECIFIED,
  })
}

function sessionInfoMessage(info: unknown) {
  return agentMessage({ type: 'agent_session_info', info })
}

describe('wireRunningToolToUpdate', () => {
  it('translates an elapsed_ms payload', () => {
    expect(wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Bash',
      elapsed_ms: 30_000,
    }))
      .toEqual({
        ...span('toolu_A'),
        elapsedMs: 30_000,
      })
  })

  // The store keys an entry by the session and the span together, so the
  // translation must carry the session the producer stated.
  it('reads the agent session the payload states', () => {
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: 'other-session', elapsed_ms: 30_000 })?.agentSessionId)
      .toBe('other-session')
  })

  // A command can produce no output while it runs.
  // Its empty output tail remains a real value, so check the key's presence.
  it('reads the output tail and its truncation flag', () => {
    expect(wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      output_tail: 'building...\n',
      output_truncated: true,
    }))
      .toEqual({
        ...span('toolu_A'),
        outputTail: 'building...\n',
        outputTruncated: true,
      })
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, output_tail: '' }))
      .toEqual({
        ...span('toolu_A'),
        outputTail: '',
        outputTruncated: false,
      })
  })

  // An elapsed update supplies no output tail. Retain the tail from the last output frame because the
  // two event types report different fields.

  it('leaves the tail off an update that states none', () => {
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, elapsed_ms: 30_000 }))
      .toEqual({
        ...span('toolu_A'),
        elapsedMs: 30_000,
      })
  })

  // An absent session becomes an empty string, as it does in messageSpanKey.
  // The progress update and its row therefore use the same key.
  it('reads a missing or unusable agent session as an empty string', () => {
    for (const value of [undefined, null, 42, {}]) {
      expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: value, elapsed_ms: 30_000 })?.agentSessionId)
        .toBe('')
    }
  })

  it('translates a subagent-retry payload, every field camel-cased', () => {
    expect(wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Agent',
      subagent_type: 'Explore',
      retry: RETRY_WIRE,
    })).toEqual({
      ...span('toolu_A'),
      retry: RETRY,
    })
  })

  // The tool row supplies the tool name and subagent type. The progress badge uses neither
  // field, so the translation omits them.

  it('drops the tool name and the subagent type, which no reader wants', () => {
    const update = wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Agent',
      subagent_type: 'Explore',
      elapsed_ms: 30_000,
    })
    expect(update).toEqual({
      ...span('toolu_A'),
      elapsedMs: 30_000,
    })
  })

  it('carries an explicit null retry through as null -- the resolved signal', () => {
    const update = wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Agent',
      retry: null,
    })
    expect(update).toEqual({
      ...span('toolu_A'),
      retry: null,
    })
  })

  it('leaves `retry` absent when the payload omits it, so an elapsed update cannot clear one', () => {
    const update = wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Bash',
      elapsed_ms: 30_000,
    })
    expect(update && 'retry' in update).toBe(false)
  })

  // The permission check has the same three states as the retry. A value that
  // is neither `true` nor an explicit null carries no decision, so it leaves the
  // entry's check alone rather than inventing one.
  it('translates the permission check as true, null, or absent', () => {
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, permission_check: true })?.permissionCheck).toBe(true)
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, permission_check: null })?.permissionCheck).toBeNull()
    for (const value of ['true', 1, false, 0, undefined, {}, []]) {
      const update = wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, permission_check: value })
      expect(update && 'permissionCheck' in update).toBe(false)
    }
  })

  it('leaves `permissionCheck` absent when the payload omits it', () => {
    const update = wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Bash',
      elapsed_ms: 30_000,
    })
    expect(update && 'permissionCheck' in update).toBe(false)
  })

  it('rejects a payload that identifies no span', () => {
    for (const value of [
      undefined,
      null,
      'x',
      42,
      {},
      { span_id: '' },
      { span_id: 7 },
    ])
      expect(wireRunningToolToUpdate(value)).toBeUndefined()
  })

  it('drops an elapsed duration that is not a usable number', () => {
    // Without validation, NaN and Infinity produce an invalid start anchor.
    // A negative elapsed time is not a duration.
    for (const elapsed of [
      Number.NaN,
      Number.POSITIVE_INFINITY,
      -5,
      '30000',
      null,
    ]) {
      const update = wireRunningToolToUpdate({
        span_id: 'toolu_A',
        agent_session_id: SESSION,
        tool_name: 'Bash',
        elapsed_ms: elapsed,
      })
      expect(update && 'elapsedMs' in update).toBe(false)
    }
  })

  // An unreadable retry leaves the key absent and retains the last attempt. Only explicit null
  // clears it. A partial badge must not display an invented 0/0 count.

  it('omits a retry it cannot read, so a live badge survives an unknown shape', () => {
    for (const retry of [
      { attempt: 2 },
      { max_retries: 5 },
      { attempt: '2', max_retries: 5 },
      'x',
      42,
      [],
      undefined,
    ]) {
      const update = wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, retry })
      expect(update && 'retry' in update).toBe(false)
    }
  })

  it('reads only an explicit null as the resolved signal', () => {
    expect(wireRunningToolToUpdate({ span_id: 'toolu_A', agent_session_id: SESSION, retry: null })?.retry).toBeNull()
  })

  it('forwards a zero elapsed duration -- the Worker emits 0 when a tool span opens', () => {
    expect(wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      tool_name: 'Bash',
      elapsed_ms: 0,
    }))
      .toEqual({
        ...span('toolu_A'),
        elapsedMs: 0,
      })
  })

  it('supplies defaults for the retry fields the agent left out', () => {
    expect(wireRunningToolToUpdate({
      span_id: 'toolu_A',
      agent_session_id: SESSION,
      retry: { attempt: 1, max_retries: 3 },
    })?.retry)
      .toEqual({
        attempt: 1,
        maxRetries: 3,
        retryDelayMs: 0,
        errorStatus: null,
        errorCategory: '',
      })
  })
})

describe('handleAgentSessionInfo running_tool', () => {
  function stores() {
    return {
      agentSessionStore: createAgentSessionStore(),
      chatStore: createChatStore(),
    }
  }

  it('applies a running_tool payload to the chat store and consumes the message', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        const msg = sessionInfoMessage({
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Bash',
            elapsed_ms: 30_000,
          },
        })
        expect(handleAgentSessionInfo('a1', parseMessageContent(msg), s)).toBe(true)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))).toEqual({ startedAtMs: now - 30_000 })
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  // The worker does not persist this session-info message.
  // The handler consumes it without creating a transcript row.
  it('never adds the payload to the message window', () => {
    createRoot((dispose) => {
      installTestLayoutBridge({ workspaceId: 'tool-progress-messages' })
      const s = {
        ...stores(),
        ...createTestTabStores('tool-progress-messages'),
        visibleKeyForTile: () => null,
        getActiveWorkspaceId: () => 'tool-progress-messages',
      }
      const msg = sessionInfoMessage({
        thinking_tokens: 42,
        output_bytes: 2048,
        output_bytes_minimum: true,
        running_tool: {
          span_id: 'toolu_A',
          agent_session_id: SESSION,
          tool_name: 'Bash',
          elapsed_ms: 30_000,
        },
      })
      handleAgentMessage('a1', msg, s, 'live')
      expect(s.chatStore.getMessages('a1')).toHaveLength(0)
      expect(s.chatStore.getMessageVersion('a1')).toBe(0)
      handleAgentMessage('a1', agentMessage({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'A real transcript row.' },
          ],
        },
      }), s, 'live')
      expect(s.chatStore.getMessages('a1')).toHaveLength(1)
      expect(s.chatStore.getMessageVersion('a1')).toBeGreaterThan(0)
      dispose()
    })
  })

  it('merges a retry over an elapsed anchor without rewinding it', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Agent',
            elapsed_ms: 90_000,
          },
        })), s)
        // A retry frame omits elapsed_ms so it keeps the anchor unchanged.
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Agent',
            subagent_type: 'Explore',
            retry: RETRY_WIRE,
          },
        })), s)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))).toEqual({
          startedAtMs: now - 90_000,
          retry: RETRY,
        })
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  it('clears the retry on the resolved signal and keeps the start anchor', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Agent',
            elapsed_ms: 90_000,
            retry: RETRY_WIRE,
          },
        })), s)
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Agent',
            retry: null,
          },
        })), s)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.retry).toBeUndefined()
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBe(now - 90_000)
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  it('starts and ends the permission check from the running_tool payload', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: { span_id: 'toolu_A', agent_session_id: SESSION, elapsed_ms: 90_000 },
        })), s)
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: { span_id: 'toolu_A', agent_session_id: SESSION, permission_check: true },
        })), s)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.permissionCheck).toBe(true)
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: { span_id: 'toolu_A', agent_session_id: SESSION, permission_check: null },
        })), s)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.permissionCheck).toBeUndefined()
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBe(now - 90_000)
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  // The store uses the session ID and span ID together.
  // An update must not touch another session that reuses the span ID.
  it('keeps the entries of two provider sessions apart', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: { span_id: 'toolu_A', agent_session_id: 'sess-1', elapsed_ms: 30_000 },
        })), s)
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          running_tool: { span_id: 'toolu_A', agent_session_id: 'sess-2', elapsed_ms: 90_000 },
        })), s)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A', 'sess-1'))?.startedAtMs).toBe(now - 30_000)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A', 'sess-2'))?.startedAtMs).toBe(now - 90_000)
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  // The handler consumes a frame it cannot translate instead of leaving it for
  // the transcript. A payload with no span id joins these shapes: nothing could
  // carry its badge, so the progress badge of a running span must survive them.
  it('consumes a running_tool the translation rejects and preserves the progress badge', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        s.chatStore.applyToolProgress('a1', {
          ...span('toolu_A'),
          elapsedMs: 30_000,
        })
        for (const value of [
          'x',
          42,
          {},
          { agent_session_id: SESSION, tool_name: 'Bash', elapsed_ms: 30_000 },
        ])
          expect(handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({ running_tool: value })), s)).toBe(true)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))).toEqual({ startedAtMs: now - 30_000 })
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  it('clears all tool progress when running_tool is null', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        s.chatStore.applyToolProgress('a1', {
          ...span('toolu_A'),
          elapsedMs: 30_000,
          outputTail: 'running',
        })
        s.chatStore.applyToolProgress('a1', {
          ...span('toolu_B'),
          elapsedMs: 60_000,
        })
        s.chatStore.applyToolProgress('a2', {
          ...span('toolu_A'),
          elapsedMs: 15_000,
        })

        expect(handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({ running_tool: null })), s)).toBe(true)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))).toBeUndefined()
        expect(s.chatStore.getToolProgress('a1', span('toolu_B'))).toBeUndefined()
        expect(s.chatStore.getToolProgress('a2', span('toolu_A'))?.startedAtMs).toBe(now - 15_000)
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })

  it('still applies the scalar keys of a payload that carries both', () => {
    createRoot((dispose) => {
      const now = 1_000_000
      vi.spyOn(Date, 'now').mockReturnValue(now)
      try {
        const s = stores()
        handleAgentSessionInfo('a1', parseMessageContent(sessionInfoMessage({
          total_cost_usd: 1.5,
          running_tool: {
            span_id: 'toolu_A',
            agent_session_id: SESSION,
            tool_name: 'Bash',
            elapsed_ms: 30_000,
          },
        })), s)
        expect(s.agentSessionStore.getInfo('a1').totalCostUsd).toBe(1.5)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBe(now - 30_000)
      }
      finally {
        vi.restoreAllMocks()
      }
      dispose()
    })
  })
})

// The per-span cleanup handles a normal tool result. Lifecycle cleanup removes remaining spans
// when their result rows never arrive.

describe('tool progress is cleared at every turn and agent boundary', () => {
  const WS = 'ws-1'

  /** Supply the stores that each boundary handler requires, with two spans that run. */
  function boundaryStores() {
    const harness = installTestLayoutBridge({ workspaceId: WS })
    void harness
    const tabs = createTestTabStores(WS)
    const chatStore = createChatStore()
    // toolu_A also holds a permission check, so every boundary test proves that
    // a live check cannot survive a turn or agent boundary.
    chatStore.applyToolProgress('a1', {
      ...span('toolu_A'),
      elapsedMs: 30_000,
      permissionCheck: true,
    })
    chatStore.applyToolProgress('a1', {
      ...span('toolu_B'),
      elapsedMs: 60_000,
    })
    const agentSessionStore = createAgentSessionStore()
    // The thinking counter and tool badges both describe the live turn.
    // Seed both so each boundary test checks that the handler clears them together.
    agentSessionStore.applyProgress('a1', {
      revision: 1,
      thinkingTokens: 500,
      output: { bytes: 2048, minimum: true },
    })
    return {
      agentSessionStore,
      chatStore,
      controlStore: createControlStore(),
      view: tabs.view,
      metadata: tabs.metadata,
      visibleKeyForTile: (tileId: string) => tabs.selection.activeKeyForTile(tileId),
      getActiveWorkspaceId: () => WS as string | null,
      tabs,
    }
  }

  function running(chatStore: ReturnType<typeof createChatStore>) {
    return [
      chatStore.getToolProgress('a1', span('toolu_A')),
      chatStore.getToolProgress('a1', span('toolu_B')),
    ]
      .filter(Boolean)
  }

  /**
   * Each lifecycle or progress-reset boundary must clear every live indicator.
   * A lost connection can omit the worker's explicit counter clear.
   * The lifecycle handler must clear every live field. Otherwise, an indicator stays stale for the rest of the session.
   * A handler that calls only clearToolProgress fails these checks.
   * A control request clears neither indicator. Its separate case checks that rule.
   */
  function expectNothingLive(s: ReturnType<typeof boundaryStores>) {
    expect(running(s.chatStore)).toHaveLength(0)
    expect(s.agentSessionStore.getProgress('a1').thinkingTokens).toBeUndefined()
    expect(s.agentSessionStore.getProgress('a1').output).toBeUndefined()
  }

  it('keeps running tool progress and output bytes across normal, error, and interrupted dividers', () => {
    createRoot((dispose) => {
      for (const divider of [
        agentMessage({ type: 'result', subtype: 'success' }),
        agentMessage({ type: 'result', subtype: 'error_during_execution', is_error: true }),
        agentMessage({
          turn: { id: 't1', status: 'completed' },
        }, { agentProvider: AgentProvider.CODEX }),
        agentMessage({
          turn: {
            id: 't1',
            status: 'failed',
            error: { message: '400 Bad Request' },
          },
        }, { agentProvider: AgentProvider.CODEX }),
        agentMessage({ type: 'result', subtype: 'success' }, { completion: MessageCompletion.INTERRUPTED }),
        agentMessage({ type: 'result', subtype: 'cancelled' }, { agentProvider: AgentProvider.CLAUDE_CODE }),
        agentMessage({
          turn: { id: 't1', status: 'interrupted' },
        }, { agentProvider: AgentProvider.CODEX }),
        agentMessage({ stopReason: 'cancelled' }, { agentProvider: AgentProvider.GROK_BUILD }),
        agentMessage({
          role: 'result',
          content: { stopReason: 'cancelled' },
        }, { agentProvider: AgentProvider.GROK_BUILD }),
        agentMessage({
          method: 'session.event',
          params: {
            event: {
              type: 'session.idle',
              data: { aborted: true },
            },
          },
        }, { agentProvider: AgentProvider.GITHUB_COPILOT }),
        agentMessage({
          type: 'agent_end',
          messages: [
            { role: 'assistant', stopReason: 'aborted' },
          ],
        }, { agentProvider: AgentProvider.PI }),
        agentMessage({
          type: 'agent_end',
          messages: [
            { role: 'assistant', stopReason: 'aborted' },
          ],
        }, { agentProvider: AgentProvider.OH_MY_PI }),
      ]) {
        const s = boundaryStores()
        s.chatStore.setTurnRetryOffer('a1', { turnId: 't1', model: 'fast' })
        s.chatStore.setPromptSuggestion('a1', { text: 'next step' })
        handleResultDivider('a1', divider, parseMessageContent(divider), s, 'live')
        expect(s.agentSessionStore.getProgress('a1').thinkingTokens).toBeUndefined()
        expect(s.chatStore.getTurnRetryOffer('a1')).toBeUndefined()
        expect(s.chatStore.getPromptSuggestion('a1')).toBeUndefined()
        expect(s.agentSessionStore.getProgress('a1').output?.bytes).toBe(2048)
        expect(running(s.chatStore)).toHaveLength(2)
        expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.permissionCheck).toBe(true)
      }
      dispose()
    })
  })

  it('ignores model text in progress updates and rejects stale counters', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      function apply(revision: number, fields: Record<string, unknown>) {
        const msg = sessionInfoMessage({ generation_progress_revision: revision, ...fields })
        expect(handleAgentSessionInfo('a1', parseMessageContent(msg), s)).toBe(true)
      }
      apply(2, { thinking_tokens: 12, live_reasoning: 'Check', live_answer: 'Answer' })
      expect(s.agentSessionStore.getProgress('a1')).toEqual({ revision: 2, thinkingTokens: 12 })
      apply(3, {})
      apply(2, { thinking_tokens: 19 })
      expect(s.agentSessionStore.getProgress('a1')).toEqual({ revision: 3 })
      expect(s.chatStore.getMessages('a1')).toHaveLength(0)
      dispose()
    })
  })

  it('clears tool progress and generation progress on worker progress reset for the target agent only', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      s.chatStore.applyToolProgress('a2', {
        ...span('toolu_A'),
        elapsedMs: 45_000,
      })
      s.agentSessionStore.applyProgress('a2', {
        revision: 1,
        thinkingTokens: 120,
        output: { bytes: 512, minimum: false },
      })
      const reset = sessionInfoMessage({
        running_tool: null,
        thinking_tokens: 0,
        output_bytes: 0,
        generation_progress_revision: 2,
      })
      expect(handleAgentSessionInfo('a1', parseMessageContent(reset), s)).toBe(true)
      expectNothingLive(s)
      expect(s.chatStore.getToolProgress('a2', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')
      expect(s.agentSessionStore.getProgress('a2').thinkingTokens).toBe(120)
      expect(s.agentSessionStore.getProgress('a2').output).toEqual({ bytes: 512, minimum: false })
      dispose()
    })
  })

  it('the agent going INACTIVE clears every live indicator', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      handleAgentInactive('a1', { agentSessionId: 'sess-1' } as unknown as AgentStatusChange, 'live', s)
      expectNothingLive(s)
      dispose()
    })
  })

  it('a context clear clears every live indicator', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      const msg = agentMessage({ type: 'context_cleared' }, { source: MessageSource.LEAPMUX })
      applyNotificationMetadata('a1', msg, parseMessageContent(msg), s, 'live')
      expectNothingLive(s)
      dispose()
    })
  })

  /**
   * A control request does not infer a counter lifecycle. The Worker sends the
   * progress reset before it sends the request.
   */
  it('a control request keeps live state until the Worker reset arrives', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      const req = {
        requestId: 'r1',
        agentId: 'a1',
        agentProvider: AgentProvider.DEVIN,
        payload: new TextEncoder().encode(JSON.stringify({ method: 'x' })),
      } as unknown as AgentControlRequest
      s.controlStore.reconcileAgentControls('a1', [req])
      expect(s.controlStore.getRequests('a1')[0]?.agentProvider).toBe(AgentProvider.DEVIN)
      expect(running(s.chatStore)).toHaveLength(2)
      expect(s.chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')
      expect(s.agentSessionStore.getProgress('a1').thinkingTokens).toBe(500)
      expect(s.agentSessionStore.getProgress('a1').output?.bytes).toBe(2048)
      dispose()
    })
  })

  it('closing the agent reclaims its spans', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      s.chatStore.forgetAgent('a1')
      expect(running(s.chatStore)).toHaveLength(0)
      dispose()
    })
  })

  it('leaves another agent\'s spans alone when one agent becomes inactive', () => {
    createRoot((dispose) => {
      const s = boundaryStores()
      s.chatStore.applyToolProgress('a2', {
        ...span('toolu_A'),
        elapsedMs: 30_000,
      })
      handleAgentInactive('a1', { agentSessionId: 'sess-1' } as unknown as AgentStatusChange, 'live', s)
      expectNothingLive(s)
      expect(s.chatStore.getToolProgress('a2', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')
      dispose()
    })
  })
})

describe('dropFinishedToolProgress', () => {
  function seeded() {
    const chatStore = createChatStore()
    // A live permission check rides the entry, so every drop test proves that a
    // finished call cannot leave one behind.
    chatStore.applyToolProgress('a1', {
      ...span('toolu_A'),
      elapsedMs: 30_000,
      permissionCheck: true,
    })
    return { chatStore, agentSessionStore: createAgentSessionStore() }
  }

  it('drops the span when its tool_result row lands', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      // A Claude tool_result arrives as a `user` envelope carrying the block.
      const msg = agentMessage(
        {
          type: 'user',
          message: {
            content: [
              { type: 'tool_result', tool_use_id: 'toolu_A', content: 'ok' },
            ],
          },
        },
        { spanId: 'toolu_A' },
      )
      dropFinishedToolProgress('a1', msg, parseMessageContent(msg), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))).toBeUndefined()
      dispose()
    })
  })

  // Resolve the payload before reading its result role. A result that only the supplement
  // establishes must still clear its progress.

  it('drops the span from the resolved result role', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      const msg = agentMessage(
        {
          id: 'native-result',
          role: 'result',
          seq: 3,
          content: {
            sessionUpdate: 'tool_call_update',
            toolCallId: 'toolu_A',
            status: 'completed',
            content: [],
          },
        },
        { spanId: 'toolu_A', agentProvider: AgentProvider.GROK_BUILD },
      )
      const parsed = parseMessageContent(msg)
      expect(parsed.parentObject).not.toHaveProperty('sessionUpdate')
      dropFinishedToolProgress('a1', msg, parsed, stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))).toBeUndefined()
      dispose()
    })
  })

  // The cleanup key must match the progress key. Another native session can reuse the span ID
  // and must retain its own progress.

  it('drops nothing for a result row of another provider session', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      const content = {
        type: 'user',
        message: {
          content: [
            { type: 'tool_result', tool_use_id: 'toolu_A', content: 'ok' },
          ],
        },
      }
      const stranger = agentMessage(content, { spanId: 'toolu_A', agentSessionId: 'other-session' })
      dropFinishedToolProgress('a1', stranger, parseMessageContent(stranger), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')

      const own = agentMessage(content, { spanId: 'toolu_A' })
      dropFinishedToolProgress('a1', own, parseMessageContent(own), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))).toBeUndefined()
      dispose()
    })
  })

  it('leaves the span alone for the tool_use row that OPENED it', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      const msg = agentMessage(
        {
          type: 'assistant',
          message: {
            content: [
              {
                type: 'tool_use',
                id: 'toolu_A',
                name: 'Bash',
                input: {},
              },
            ],
          },
        },
        { spanId: 'toolu_A' },
      )
      dropFinishedToolProgress('a1', msg, parseMessageContent(msg), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')
      dispose()
    })
  })

  it('leaves the span alone for a row that carries no span at all', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      const msg = agentMessage({
        type: 'assistant',
        message: {
          content: [
            { type: 'text', text: 'hi' },
          ],
        },
      })
      dropFinishedToolProgress('a1', msg, parseMessageContent(msg), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))?.startedAtMs).toBeTypeOf('number')
      dispose()
    })
  })

  it('drops only the span whose result landed', () => {
    createRoot((dispose) => {
      const stores = seeded()
      const { chatStore } = stores
      chatStore.applyToolProgress('a1', {
        ...span('toolu_B'),
        elapsedMs: 60_000,
      })
      const msg = agentMessage(
        {
          type: 'user',
          message: {
            content: [
              { type: 'tool_result', tool_use_id: 'toolu_A', content: 'ok' },
            ],
          },
        },
        { spanId: 'toolu_A' },
      )
      dropFinishedToolProgress('a1', msg, parseMessageContent(msg), stores)
      expect(chatStore.getToolProgress('a1', span('toolu_A'))).toBeUndefined()
      expect(chatStore.getToolProgress('a1', span('toolu_B'))?.startedAtMs).toBeTypeOf('number')
      dispose()
    })
  })
})
