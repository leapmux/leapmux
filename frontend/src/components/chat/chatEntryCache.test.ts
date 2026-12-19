import type { ClassifiedEntryCacheDeps } from './chatEntryCache'
import type { ResolvedMessage } from './messageContextResolver'
import type { NotificationEntry } from './model/notification'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ToolSpanRole } from '~/lib/messageSpan'
import { create } from '@bufbuild/protobuf'
import { createRoot, createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { ZCODE_EVENT, ZCODE_TOOL, ZCODE_TOOL_KIND } from '~/generated/contracts/zcode-protocol'
import { AgentChatMessageSchema, AgentProvider, AvailableOptionGroupSchema, AvailableOptionSchema, ContentCompression, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { invalidateMessageParseCache } from '~/lib/messageParser'
import { messageSpanKey } from '~/lib/messageSpan'
import { clearSettingsLabelCache, updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { createClassifiedEntryCache, createRequestRowPresence, heightKeyForEntry, listedRequestSpanKeys, renderKeyForEntry } from './chatEntryCache'
import { resolvedSpanRole } from './providers/registry'
import { prepareMessage } from './rowPreparation'
import * as rowPreparation from './rowPreparation'

describe('createClassifiedEntryCache compaction history', () => {
  it('hides a native stored start through the real provider reader', () => {
    createRoot((dispose) => {
      try {
        const native = (id: string, seq: bigint, method: string) => create(AgentChatMessageSchema, {
          id,
          seq,
          source: MessageSource.AGENT,
          agentProvider: AgentProvider.CODEX,
          contentCompression: ContentCompression.NONE,
          content: new TextEncoder().encode(JSON.stringify({
            method,
            params: {
              threadId: 'thread',
              item: { id: 'compact', type: 'contextCompaction' },
            },
          })),
        })
        const messages = [
          native('start', 1n, 'item/started'),
          native('end', 2n, 'item/completed'),
        ]
        const cache = createClassifiedEntryCache({
          messages: () => messages,
          role: () => 'other',
          showHiddenMessages: () => false,
        })
        const ids = cache.visibleEntries().map(entry => entry.message.id)
        expect(cache.getEntry('end')?.category.kind).toBe('notification')
        expect(ids).toEqual(['end'])
      }
      finally {
        dispose()
      }
    })
  })
  it.each([
    [
      'keeps an unknown start without an end',
      false,
      false,
      false,
      ['start'],
    ],
    [
      'keeps an unknown start before a micro end',
      true,
      true,
      false,
      ['start', 'end'],
    ],
    [
      'shows an unknown start when hidden messages are enabled',
      true,
      false,
      true,
      ['start', 'end'],
    ],
  ] as const)('%s', (_, hasEnd, micro, showHidden, expected) => {
    createRoot((dispose) => {
      try {
        const frame = (id: string, content: unknown) => create(AgentChatMessageSchema, {
          id,
          source: MessageSource.AGENT,
          agentProvider: AgentProvider.CLAUDE_CODE,
          contentCompression: ContentCompression.NONE,
          content: new TextEncoder().encode(JSON.stringify(content)),
        })
        const messages = [
          frame('start', { type: 'system', subtype: 'status', status: 'compacting' }),
        ]
        if (hasEnd) {
          messages.push(frame('end', {
            type: 'system',
            subtype: micro ? 'microcompact_boundary' : 'compact_boundary',
          }))
        }
        const cache = createClassifiedEntryCache({
          messages: () => messages,
          role: () => 'other',
          showHiddenMessages: () => showHidden,
        })
        expect(cache.visibleEntries().map(entry => entry.message.id)).toEqual(expected)
        expect(cache.getEntry('start')?.category.kind).toBe('unknown')
      }
      finally {
        dispose()
      }
    })
  })
  it.each([
    [
      'hides a stored start that a later end follows',
      true,
      false,
      false,
      false,
      ['middle', 'end'],
    ],
    [
      'keeps a start without a later end',
      false,
      false,
      false,
      false,
      ['start', 'middle'],
    ],
    [
      'keeps a mixed row',
      true,
      true,
      false,
      false,
      ['start', 'middle', 'end'],
    ],
    [
      'shows the start with hidden messages enabled',
      true,
      false,
      true,
      false,
      ['start', 'middle', 'end'],
    ],
    [
      'keeps a start before a micro end',
      true,
      false,
      false,
      true,
      ['start', 'middle', 'end'],
    ],
  ] as const)('%s', (_, hasEnd, mixed, showHidden, micro, expected) => {
    const original = rowPreparation.prepareMessage
    const prepare = vi.spyOn(rowPreparation, 'prepareMessage').mockImplementation((message, options) => {
      const prepared = original(message, options)
      const entries: NotificationEntry[] = message.id === 'start'
        ? [
            { kind: 'compaction', phase: 'start' },
            ...(mixed
              ? [
                  { kind: 'text' as const, text: 'Keep this notice' },
                ]
              : []),
          ]
        : [
            { kind: 'compaction', phase: 'end', micro },
          ]
      return message.id === 'middle'
        ? prepared
        : {
            ...prepared,
            category: { kind: 'notification', entries },
            compactionStartOnly: message.id === 'start' && !mixed,
          }
    })
    try {
      createRoot((dispose) => {
        const messages = [
          assistantText('start', 1n, ''),
          assistantText('middle', 2n, 'Answer'),
        ]
        if (hasEnd)
          messages.push(assistantText('end', 3n, ''))
        const cache = createClassifiedEntryCache({
          messages: () => messages,
          role: () => 'other',
          showHiddenMessages: () => showHidden,
        })
        expect(cache.visibleEntries().map(entry => entry.message.id)).toEqual(expected)
        expect(cache.visibleEntries().find(entry => entry.message.id === 'middle')).toBe(cache.getEntry('middle'))
        dispose()
      })
    }
    finally {
      prepare.mockRestore()
    }
  })
})

/**
 * A ZCode `scheduled` ExitPlanMode call whose own frame carries no arguments: the
 * plan arrives through the SUPPLEMENTAL stream, so the raw bytes and the resolved
 * payload are two different rows -- `tool_use` before the supplement lands,
 * `assistant_plan` after it. The freshest case a cache dimension can name: the
 * category itself moves, not just the body.
 */
function zcodeScheduledExitPlanMode(supplementalPlan?: string): AgentChatMessage {
  const encode = (value: unknown) => new TextEncoder().encode(JSON.stringify(value))
  return create(AgentChatMessageSchema, {
    id: 'z1',
    source: MessageSource.AGENT,
    content: encode({
      type: ZCODE_EVENT.ToolUpdated,
      payload: {
        kind: ZCODE_TOOL_KIND.Scheduled,
        toolCallId: 'call-1',
        toolName: ZCODE_TOOL.ExitPlanMode,
        input: {},
      },
      sessionId: 's-1',
      seq: 1,
    }),
    contentCompression: ContentCompression.NONE,
    supplementalContentCompression: ContentCompression.NONE,
    // Omitted (not undefined) while no supplement has landed; `create` rejects an explicit undefined.
    ...(supplementalPlan === undefined
      ? {}
      : {
          supplementalContent: encode({
            provider: {
              type: ZCODE_EVENT.ToolUpdated,
              payload: {
                kind: ZCODE_TOOL_KIND.Scheduled,
                toolCallId: 'call-1',
                input: { plan: supplementalPlan },
              },
            },
          }),
        }),
    supplementalRevision: supplementalPlan === undefined
      ? 0n
      : 1n,
    seq: 4n,
    agentProvider: AgentProvider.ZCODE,
    spanId: 'call-1',
  })
}

/** A Claude assistant text row (classifies visible). */
function assistantText(id: string, seq: bigint, text: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'assistant',
      message: {
        content: [
          { type: 'text', text },
        ],
      },
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

/** A Codex assistant row that reads no settings labels. */
function codexAssistantText(): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: 'codex-text',
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      item: { id: 'text-1', type: 'agentMessage', text: 'Hello' },
    })),
    contentCompression: ContentCompression.NONE,
    seq: 1n,
    agentProvider: AgentProvider.CODEX,
  })
}

/** A persisted settings change whose display names require provider metadata. */
function settingsChangedNotification(): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: 'settings-1',
    source: MessageSource.LEAPMUX,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'notification_thread',
      messages: [
        {
          type: 'settings_changed',
          changes: {
            permissionMode: { old: 'default', new: 'plan' },
          },
        },
      ],
    })),
    contentCompression: ContentCompression.NONE,
    seq: 1n,
    agentProvider: AgentProvider.CODEX,
  })
}

/** An empty Codex reasoning row: hidden until its span streams (assistant_thinking). */
function emptyCodexReasoning(id: string, seq: bigint, spanId: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      item: {
        type: 'reasoning',
        id: spanId,
        summary: [],
        content: [],
      },
      threadId: 't',
      turnId: 'u',
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CODEX,
    spanId,
    spanType: 'reasoning',
  })
}

/** A Claude tool_result row (classifies tool_result; sizes its diff from its request). */
function claudeToolResult(id: string, seq: bigint, spanId: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'user',
      message: {
        role: 'user',
        content: [
          { type: 'tool_result', tool_use_id: 'toolu_1', content: 'done' },
        ],
      },
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
    spanId,
  })
}

/** A Claude tool_use row that can render hidden paired tool_result data. */
function claudeToolUse(id: string, seq: bigint, spanId: string, toolName = 'TaskGet'): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'assistant',
      message: {
        role: 'assistant',
        content: [
          {
            type: 'tool_use',
            id: 'toolu_1',
            name: toolName,
            input: { task_id: 'task-1' },
          },
        ],
      },
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
    spanId,
  })
}

/** A completed ACP update, whose category is tool_use but whose span role is result. */
function acpToolResult(id: string, seq: bigint, spanId: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      sessionUpdate: 'tool_call_update',
      toolCallId: spanId,
      status: 'completed',
      rawOutput: 'No file changes occurred.',
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.GROK_BUILD,
    spanId,
    spanType: 'edit',
  })
}

/**
 * A Claude user row forwarded from a subagent. It carries `parent_tool_use_id`,
 * so it classifies as the prompt SENT to the subagent in the parent's transcript
 * and as an ordinary user message inside the child's own.
 */
function forwardedUserText(id: string, seq: bigint, parentToolUseId: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'user',
      parent_tool_use_id: parentToolUseId,
      message: {
        role: 'user',
        content: [
          { type: 'text', text: 'keep going' },
        ],
      },
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

function createTestClassifiedEntryCache(
  deps: Omit<ClassifiedEntryCacheDeps, 'role'> & Partial<Pick<ClassifiedEntryCacheDeps, 'role'>>,
) {
  return createClassifiedEntryCache({
    ...deps,
    role: deps.role ?? (message => resolvedSpanRole(prepareMessage(message).resolved, message.agentProvider)),
  })
}

describe('createClassifiedEntryCache', () => {
  it('draws a stored Antigravity opening connector on the request body', () => {
    createRoot((dispose) => {
      const existing = { type: 'active', span_id: 'first', color: 2 }
      const connector = { type: 'connector', span_id: 'second', color: 5 }
      const request = create(AgentChatMessageSchema, {
        id: 'request',
        seq: 1n,
        source: MessageSource.AGENT,
        agentProvider: AgentProvider.ANTIGRAVITY_CLI,
        spanId: 'second',
        spanColor: 5,
        spanLines: JSON.stringify([existing, null, connector]),
        contentCompression: ContentCompression.NONE,
        content: new TextEncoder().encode(JSON.stringify({
          type: 'CORTEX_STEP_TYPE_GENERIC',
          status: 'CORTEX_STEP_STATUS_PENDING',
        })),
      })
      const end = { ...connector, type: 'connector_end' }
      const result = create(AgentChatMessageSchema, {
        ...request,
        id: 'result',
        seq: 2n,
        spanLines: JSON.stringify([existing, null, end]),
        content: new TextEncoder().encode(JSON.stringify({
          type: 'CORTEX_STEP_TYPE_VIEW_FILE',
          status: 'CORTEX_STEP_STATUS_DONE',
        })),
      })
      const cache = createTestClassifiedEntryCache({
        messages: () => [request, result],
        showHiddenMessages: () => false,
      })
      expect(cache.visibleEntries().map(entry => entry.parsedSpanLines)).toEqual([
        [existing, null],
        [existing, null, end],
      ])
      dispose()
    })
  })

  it('rebuilds settings labels when provider option metadata arrives after history', () => {
    createRoot((dispose) => {
      clearSettingsLabelCache()
      const cache = createTestClassifiedEntryCache({
        messages: () => [
          settingsChangedNotification(),
        ],
        showHiddenMessages: () => false,
      })
      const before = cache.visibleEntries()[0]!
      expect(before.category).toMatchObject({
        kind: 'notification',
        entries: [
          {
            kind: 'settings-changed',
            changes: [
              { label: 'Permission Mode', old: 'default', new: 'plan' },
            ],
          },
        ],
      })

      updateSettingsLabelCache(AgentProvider.CODEX, [
        create(AvailableOptionGroupSchema, {
          id: 'permissionMode',
          label: 'Interaction Mode',
          options: [
            create(AvailableOptionSchema, { id: 'default', name: 'Default' }),
            create(AvailableOptionSchema, { id: 'plan', name: 'Plan' }),
          ],
        }),
      ])

      const after = cache.visibleEntries()[0]!
      expect(after).not.toBe(before)
      expect(after.category).toMatchObject({
        kind: 'notification',
        entries: [
          {
            kind: 'settings-changed',
            changes: [
              { label: 'Interaction Mode', old: 'Default', new: 'Plan' },
            ],
          },
        ],
      })
      clearSettingsLabelCache()
      dispose()
    })
  })

  it('keeps a same-provider row that does not read the changed label group', () => {
    createRoot((dispose) => {
      clearSettingsLabelCache()
      const cache = createTestClassifiedEntryCache({
        messages: () => [
          codexAssistantText(),
        ],
        showHiddenMessages: () => false,
      })
      const before = cache.visibleEntries()[0]!

      updateSettingsLabelCache(AgentProvider.CODEX, [
        create(AvailableOptionGroupSchema, {
          id: 'permissionMode',
          label: 'Interaction Mode',
          options: [
            create(AvailableOptionSchema, { id: 'plan', name: 'Plan' }),
          ],
        }),
      ])

      expect(cache.visibleEntries()[0]).toBe(before)
      clearSettingsLabelCache()
      dispose()
    })
  })

  it('uses the resolver-selected message and revision as the row authority', () => {
    createRoot((dispose) => {
      const stale = zcodeScheduledExitPlanMode()
      const selected = zcodeScheduledExitPlanMode('Use the selected supplement')
      stale.spanLines = '[{"type":"active","span_id":"stale"}]'
      selected.spanLines = '[{"type":"add"}]'
      const selectedPrepared = prepareMessage(selected)
      const cache = createTestClassifiedEntryCache({
        messages: () => [stale],
        resolvedMessage: () => ({
          message: selected,
          original: selectedPrepared.original,
          resolved: selectedPrepared.resolved,
          revision: {
            id: selected.id,
            seq: selected.seq,
            contentVersion: 7,
            supplementalRevision: selected.supplementalRevision,
          },
        }),
        role: () => 'request',
        showHiddenMessages: () => false,
      })
      const entry = cache.visibleEntries()[0]!
      expect(entry.message).toBe(selected)
      expect(entry.category.kind).toBe('assistant_plan')
      expect(entry.parsedSpanLines).toEqual([
        { type: 'add' },
      ])
      expect(entry.freshness.revisionKey).toContain('|7|1')
      dispose()
    })
  })
  it('rebuilds a span row\'s entry when its paired tool_use sibling becomes available', () => {
    createRoot((dispose) => {
      const [hasSibling, setHasSibling] = createSignal(false)
      // A tool_result reads its paired tool_use request for its rendered shape.
      // When the request arrives LATER (older-page prepend / reseq) the entry must
      // rebuild so the row's measured-height key changes instead of staying frozen
      // at its no-sibling shape.
      const messages = [
        claudeToolResult('r1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => hasSibling()
          ? {
              id: 'request',
              seq: 1n,
              contentVersion: 0,
              supplementalRevision: 0n,
            }
          : undefined,
        showHiddenMessages: () => true,
      })
      cache.visibleEntries()
      const before = cache.getEntry('r1')!
      expect(before.category.kind).toBe('tool_result')
      expect(before.freshness.revisionKey).not.toContain('~request=')
      // The request is indexed -> the freshness check rebuilds the entry (a new ref,
      // which busts the virtualizer's cached DOM height via the changed heightKey).
      setHasSibling(true)
      cache.visibleEntries()
      const after = cache.getEntry('r1')!
      expect(after.freshness.revisionKey).toContain('~request=')
      expect(after).not.toBe(before)
      dispose()
    })
  })

  it('tracks the request for a result role that uses the tool_use category', () => {
    createRoot((dispose) => {
      const [hasRequest, setHasRequest] = createSignal(false)
      const messages = [
        acpToolResult('result', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => hasRequest()
          ? {
              id: 'request',
              seq: 1n,
              contentVersion: 0,
              supplementalRevision: 0n,
            }
          : undefined,
        showHiddenMessages: () => false,
      })

      cache.visibleEntries()
      const before = cache.getEntry('result')!
      expect(before.category.kind).toBe('tool_use')
      expect(before.freshness.revisionKey).not.toContain('~request=')
      setHasRequest(true)
      cache.visibleEntries()
      const after = cache.getEntry('result')!
      expect(after).not.toBe(before)
      expect(after.freshness.revisionKey).toContain('~request=')
      dispose()
    })
  })

  it('rebuilds a tool_result entry when its paired request\'s content version bumps', () => {
    createRoot((dispose) => {
      // A tool_result sizes its diff from the REQUEST's input, and the request is a
      // different message: an in-place same-seq request edit bumps the REQUEST's
      // content version while the result's own seq/id/contentVersion stay put, so
      // the entry (and its heightKey) must rebuild off the request version.
      const [requestVersion, setRequestVersion] = createSignal(0)
      const messages = [
        claudeToolResult('tr1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => ({
          id: 'request',
          seq: 1n,
          contentVersion: requestVersion(),
          supplementalRevision: 0n,
        }),
        showHiddenMessages: () => true, // keep the result row visible regardless of classification
      })
      cache.visibleEntries()
      const before = cache.getEntry('tr1')!
      expect(before.category.kind).toBe('tool_result')
      expect(before.freshness.revisionKey).toMatch(/~request=\d+:request\|1\|0\|0$/)
      // The request's body is replaced in place -> its version bumps -> the result
      // rebuilds even though nothing on the result's own id/seq moved.
      setRequestVersion(1)
      cache.visibleEntries()
      const after = cache.getEntry('tr1')!
      expect(after.freshness.revisionKey).toMatch(/~request=\d+:request\|1\|1\|0$/)
      expect(after).not.toBe(before)
      dispose()
    })
  })

  it('rebuilds a tool_result entry when its paired request identity changes at the same content version', () => {
    createRoot((dispose) => {
      const [requestRevision, setRequestRevision] = createSignal({
        id: 'request-a',
        seq: 1n,
        contentVersion: 0,
        supplementalRevision: 0n,
      })
      const messages = [
        claudeToolResult('tr1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => requestRevision(),
        showHiddenMessages: () => true,
      })
      cache.visibleEntries()
      const before = cache.getEntry('tr1')!
      const beforeHeightKey = heightKeyForEntry(before, 0)

      setRequestRevision({
        id: 'request-b',
        seq: 3n,
        contentVersion: 0,
        supplementalRevision: 0n,
      })
      cache.visibleEntries()
      const after = cache.getEntry('tr1')!

      expect(after).not.toBe(before)
      expect(heightKeyForEntry(after, 0)).not.toBe(beforeHeightKey)
      dispose()
    })
  })

  // A request row never reads its result: it shows, and reports its height, before the
  // result exists. So neither its entry nor its height key changes when the result
  // lands in the window or changes in place.
  it('keeps a tool_use entry and its height key when its result lands or changes', () => {
    createRoot((dispose) => {
      const request = claudeToolUse('tu1', 1n, 'span-1')
      const result = claudeToolResult('tr1', 2n, 'span-1')
      const [messages, setMessages] = createSignal([request])
      const [resultVersion, setResultVersion] = createSignal(0)
      const cache = createTestClassifiedEntryCache({
        messages,
        contentVersionById: id => id === 'tr1'
          ? resultVersion()
          : 0,
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const before = cache.getEntry('tu1')!
      expect(before.category.kind).toBe('tool_use')
      expect(before.freshness.revisionKey).not.toContain('~result=')
      const beforeHeightKey = heightKeyForEntry(before, 0)

      setMessages([request, result])
      cache.visibleEntries()
      expect(cache.getEntry('tu1')).toBe(before)

      setResultVersion(1)
      cache.visibleEntries()
      expect(cache.getEntry('tu1')).toBe(before)
      expect(heightKeyForEntry(cache.getEntry('tu1')!, 0)).toBe(beforeHeightKey)
      dispose()
    })
  })

  it('does not rebuild a request row when an unrelated request revision changes', () => {
    createRoot((dispose) => {
      const [unrelatedVersion, setUnrelatedVersion] = createSignal(0)
      const messages = [
        claudeToolUse('current-request', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => ({
          id: 'selected-request',
          seq: 1n,
          contentVersion: unrelatedVersion(),
          supplementalRevision: 0n,
        }),
        showHiddenMessages: () => false,
      })

      cache.visibleEntries()
      const before = cache.getEntry('current-request')!
      expect(before.freshness.revisionKey).not.toContain('~request=')
      setUnrelatedVersion(1)
      cache.visibleEntries()
      expect(cache.getEntry('current-request')).toBe(before)
      dispose()
    })
  })

  it('rebuilds a non-selected tool row when its own revision changes', () => {
    createRoot((dispose) => {
      const [ownVersion, setOwnVersion] = createSignal(0)
      const messages = [
        claudeToolUse('current-request', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => ({
          id: 'selected-request',
          seq: 1n,
          contentVersion: 0,
          supplementalRevision: 0n,
        }),
        contentVersionById: () => ownVersion(),
        showHiddenMessages: () => false,
      })

      cache.visibleEntries()
      const before = cache.getEntry('current-request')!
      setOwnVersion(1)
      cache.visibleEntries()
      const after = cache.getEntry('current-request')!
      expect(after).not.toBe(before)
      expect(after.freshness.revisionKey).toContain('own=15:current-request|2|1|0')
      dispose()
    })
  })

  // The preparation MERGES the supplemental content before it classifies, so a
  // supplement that arrives late can move the CATEGORY, not just the body -- a ZCode
  // `scheduled` ExitPlanMode call is the case: its plan rides the supplemental stream,
  // and the row is a tool call until the plan lands and an assistant plan after. The
  // cached entry must follow the resolved classification, not freeze on the raw one.
  it('rebuilds an entry when the resolved classification changes', () => {
    createRoot((dispose) => {
      // A signal, because the swap must WAKE the memo: the supplement arrives as a
      // store write, and a plain array mutation is invisible to a tracked read.
      const [messages, setMessages] = createSignal([
        zcodeScheduledExitPlanMode(),
      ])
      const cache = createTestClassifiedEntryCache({
        messages: () => messages(),
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const before = cache.getEntry('z1')!
      expect(before.category.kind).toBe('tool_use')
      expect(before.freshness.revisionKey).toMatch(/own=\d+:z1\|\d+\|0\|0\d*$/)
      const beforeHeightKey = heightKeyForEntry(before, 0)

      // The supplement lands: same id, same seq, a bumped supplemental revision. The
      // freshness check rebuilds the entry, and the rebuilt entry classifies the
      // MERGED payload -- tool_use before, assistant_plan after.
      setMessages([
        zcodeScheduledExitPlanMode('Ship it'),
      ])
      cache.visibleEntries()
      const after = cache.getEntry('z1')!
      expect(after.category.kind).toBe('assistant_plan')
      expect(after).not.toBe(before)
      expect(heightKeyForEntry(after, 0)).not.toBe(beforeHeightKey)
      dispose()
    })
  })

  // The Raw JSON view reads `original` and every display reads `resolved`, and the
  // two are load-bearing APART: the merge that turns this row into a plan card must
  // never leak back into the bytes the worker stored.
  it('keeps the raw JSON parse on the original message beside the resolved one', () => {
    createRoot((dispose) => {
      const messages = [
        zcodeScheduledExitPlanMode('Ship it'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const entry = cache.getEntry('z1')!
      expect(entry.category.kind).toBe('assistant_plan')
      // The resolved payload carries the supplement-merged arguments...
      const resolved = entry.resolved.parentObject as { payload: { input: { plan?: string } } }
      expect(resolved.payload.input.plan).toBe('Ship it')
      // ...and the original keeps the stored bytes, with the arguments still absent.
      const original = entry.original.parentObject as { payload: { input: Record<string, unknown> } }
      expect(original.payload.input).toEqual({})
      expect(original.payload.input.plan).toBeUndefined()
      dispose()
    })
  })

  it('rebuilds a forwarded row when the tab\'s parent link hydrates', () => {
    createRoot((dispose) => {
      // Parent metadata can arrive after the first row. The cache must update its freshness and measurement key.
      const [isChild, setIsChild] = createSignal(false)
      const messages = [
        forwardedUserText('fu1', 3n, 'toolu_spawn'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        showHiddenMessages: () => false,
        isChildTranscript: () => isChild(),
      })
      cache.visibleEntries()
      const before = cache.getEntry('fu1')!
      expect(before.category.kind).toBe('unknown')
      expect(before.freshness.isChildTranscript).toBe(false)
      const beforeHeightKey = heightKeyForEntry(before, 0)

      setIsChild(true)
      cache.visibleEntries()
      const after = cache.getEntry('fu1')!
      expect(after.freshness.isChildTranscript).toBe(true)
      expect(after.category.kind).toBe('unknown')
      expect(after).not.toBe(before)
      expect(heightKeyForEntry(after, 0)).not.toBe(beforeHeightKey)
      dispose()
    })
  })

  it('does not consult the request version for a non-tool_result row (no spurious rebuild)', () => {
    createRoot((dispose) => {
      // An assistant_text row never sizes from a request, so its request-version
      // probe must be skipped entirely -- a bump there must NOT rebuild it.
      let requestProbeReads = 0
      const [requestVersion, setRequestVersion] = createSignal(0)
      const messages = [
        assistantText('a1', 1n, 'hi'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => {
          requestProbeReads++
          return {
            id: 'request',
            seq: 1n,
            contentVersion: requestVersion(),
            supplementalRevision: 0n,
          }
        },
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const before = cache.getEntry('a1')!
      expect(before.freshness.revisionKey).not.toContain('~request=')
      const readsAfterFirst = requestProbeReads
      setRequestVersion(1)
      cache.visibleEntries()
      const after = cache.getEntry('a1')!
      // Same reference: the assistant row never read the request version, so the
      // bump didn't wake/rebuild it. The probe count also never advanced.
      expect(after).toBe(before)
      expect(requestProbeReads).toBe(readsAfterFirst)
      dispose()
    })
  })

  it('records no request revision on a tool_use row, whose own span resolves to itself', () => {
    createRoot((dispose) => {
      // The resolver answers a tool_use row's own span WITH that row. Recording
      // it as the row's sibling request tracks the row's own content version a
      // second time, in a slot the height key reads as a sibling's.
      const [ownVersion, setOwnVersion] = createSignal(0)
      const messages = [
        claudeToolUse('tu1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => ({
          id: 'tu1',
          seq: 2n,
          contentVersion: ownVersion(),
          supplementalRevision: 0n,
        }),
        contentVersionById: () => ownVersion(),
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const before = cache.getEntry('tu1')!
      expect(before.category.kind).toBe('tool_use')
      expect(before.freshness.revisionKey).toContain('own=3:tu1|2|0|0')
      expect(before.freshness.revisionKey).not.toContain('~request=')

      setOwnVersion(1)
      cache.visibleEntries()
      const after = cache.getEntry('tu1')!
      // The row rebuilds off its OWN content version, and off that alone.
      expect(after).not.toBe(before)
      expect(after.freshness.revisionKey).toContain('own=3:tu1|2|1|0')
      expect(after.freshness.revisionKey).not.toContain('~request=')
      dispose()
    })
  })

  it('records no request revision on a spanned row that is not a tool_result', () => {
    createRoot((dispose) => {
      // A Codex reasoning row carries a span but never sizes itself from an
      // request, so the request's version is not one of its freshness dimensions.
      const [requestVersion, setRequestVersion] = createSignal(0)
      const messages = [
        emptyCodexReasoning('r1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        requestRevision: () => ({
          id: 'request',
          seq: 1n,
          contentVersion: requestVersion(),
          supplementalRevision: 0n,
        }),
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const before = cache.getEntry('r1')!
      expect(before.category.kind).not.toBe('tool_result')
      expect(before.freshness.revisionKey).not.toContain('~request=')

      setRequestVersion(1)
      cache.visibleEntries()
      expect(cache.getEntry('r1')).toBe(before)
      dispose()
    })
  })

  it('prunes departed-id entries when only hasVisibleEntries() is read (no leak)', () => {
    createRoot((dispose) => {
      // A leading HIDDEN row (cached because the emptiness scan must classify past
      // it to find a visible row) followed by a visible row.
      const [messages, setMessages] = createSignal<AgentChatMessage[]>([
        emptyCodexReasoning('r1', 1n, 'span-1'),
        assistantText('a1', 2n, 'hi'),
      ])
      const cache = createTestClassifiedEntryCache({
        messages,
        showHiddenMessages: () => false,
      })
      // Read only hasVisibleEntries(). Its derivation materializes visibleEntries,
      // which classifies and caches r1.
      expect(cache.hasVisibleEntries()).toBe(true)
      expect(cache.getEntry('r1')).toBeDefined()

      // r1 leaves the window. Reading hasVisibleEntries() again must run the shared
      // visible-entry path and prune it.
      setMessages([
        assistantText('a1', 2n, 'hi'),
      ])
      expect(cache.hasVisibleEntries()).toBe(true)
      expect(cache.getEntry('r1')).toBeUndefined()
      dispose()
    })
  })

  it('prunes a departed cached entry even when the window size is unchanged (hasVisibleEntries only)', () => {
    createRoot((dispose) => {
      // Window 1: a HIDDEN leading row (cached while the emptiness scan classifies
      // past it) followed by a visible row.
      const [messages, setMessages] = createSignal<AgentChatMessage[]>([
        emptyCodexReasoning('r1', 1n, 'span-1'),
        assistantText('a1', 2n, 'hi'),
      ])
      const cache = createTestClassifiedEntryCache({
        messages,
        showHiddenMessages: () => false,
      })
      expect(cache.hasVisibleEntries()).toBe(true)
      expect(cache.getEntry('r1')).toBeDefined()

      // Swap r1 OUT for a second VISIBLE row, keeping the window size at 2. The
      // emptiness scan short-circuits at the leading visible row a1, so it never
      // classifies (caches) a2 -- the cache stays {r1, a1}, size 2, equal to the
      // present-set size 2. A size-only prune guard (size > present.size) would
      // never fire and r1 would leak; the unconditional sweep drops it.
      setMessages([
        assistantText('a1', 2n, 'hi'),
        assistantText('a2', 3n, 'yo'),
      ])
      expect(cache.hasVisibleEntries()).toBe(true)
      expect(cache.getEntry('r1')).toBeUndefined() // pruned despite unchanged size
      dispose()
    })
  })

  it('prunes entries no longer in the window and reuses the cached ref for an unchanged row', () => {
    createRoot((dispose) => {
      const [messages, setMessages] = createSignal([
        assistantText('a1', 1n, 'hi'),
        assistantText('a2', 2n, 'yo'),
      ])
      const cache = createTestClassifiedEntryCache({
        messages,
        showHiddenMessages: () => false,
      })
      const first = cache.visibleEntries()
      expect(first.map(e => e.message.id)).toEqual(['a1', 'a2'])
      const a1Entry = first[0]
      expect(cache.getEntry('a1')).toBe(a1Entry)

      // Drop a2 from the window; a1 is a new instance with the same id+seq.
      setMessages([
        assistantText('a1', 1n, 'hi'),
      ])
      const second = cache.visibleEntries()
      expect(second.map(e => e.message.id)).toEqual(['a1'])
      expect(second[0]).toBe(a1Entry) // reused cached ref (no re-classification)
      expect(cache.getEntry('a2')).toBeUndefined() // pruned
      dispose()
    })
  })

  it('rebuilds an entry when its seq changes under a stable id (a reseq)', () => {
    createRoot((dispose) => {
      // A reseq (notification consolidation assigns MAX(seq)+1) keeps the id but moves
      // the seq -- the freshness signature's seq dimension must catch it and rebuild,
      // not hand back the pre-reseq classification.
      const [messages, setMessages] = createSignal<AgentChatMessage[]>([
        assistantText('a1', 1n, 'hi'),
      ])
      const cache = createTestClassifiedEntryCache({
        messages,
        showHiddenMessages: () => false,
      })
      const first = cache.visibleEntries()[0]
      // `?.` is the type-level guard alone; the toBe below fails just as hard without an entry.
      expect(first?.freshness.revisionKey).toContain('own=2:a1|1|')
      setMessages([
        assistantText('a1', 7n, 'hi'),
      ]) // same id, new seq
      const second = cache.visibleEntries()[0]
      expect(second).not.toBe(first) // rebuilt off the seq change
      expect(second?.freshness.revisionKey).toContain('own=2:a1|7|')
      dispose()
    })
  })

  it('rebuilds an entry when its content version bumps (same-seq in-place body change)', () => {
    createRoot((dispose) => {
      // The store reuses the proxy on a same-seq in-place body replacement, so seq
      // and the object reference don't move -- only the content version does. The
      // cache must rebuild on that bump or it renders the pre-update body.
      const versions = new Map<string, number>()
      const msg = assistantText('a1', 1n, 'hi')
      const [messages, setMessages] = createSignal<AgentChatMessage[]>([msg])
      const cache = createTestClassifiedEntryCache({
        messages,
        contentVersionById: id => versions.get(id) ?? 0,
        showHiddenMessages: () => false,
      })
      const first = cache.visibleEntries()[0]
      // `?.` is the type-level guard alone; an absent entry fails the compares below.
      const firstText = JSON.stringify(first?.original.parentObject)

      // Re-trigger the memo WITHOUT a version bump (a new array carrying the same
      // proxy): the entry must be reused, proving the version -- not the array
      // change -- is what invalidates.
      setMessages([msg])
      expect(cache.visibleEntries()[0]).toBe(first)

      // Now simulate the store's same-seq in-place merge: replace the content on the
      // SAME object, then do exactly what updateExistingMessage does -- evict the
      // by-reference parse cache, bump the content version, and re-run the memo (in
      // production the messagesByAgent mutation that accompanies the bump does this).
      ;(msg as { content: Uint8Array }).content = new TextEncoder().encode(
        JSON.stringify({
          type: 'assistant',
          message: {
            content: [
              { type: 'text', text: 'CHANGED' },
            ],
          },
        }),
      )
      invalidateMessageParseCache(msg)
      versions.set('a1', 1)
      setMessages([msg])

      const second = cache.visibleEntries()[0]
      expect(second).not.toBe(first) // rebuilt, not the stale cached ref
      expect(JSON.stringify(second?.original.parentObject)).not.toBe(firstText) // reflects the new body
      dispose()
    })
  })

  it('shows hidden entries when showHiddenMessages is on', () => {
    createRoot((dispose) => {
      const [showHidden, setShowHidden] = createSignal(false)
      const messages = [
        assistantText('a1', 1n, 'hi'),
        emptyCodexReasoning('r1', 2n, 'span-1'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        showHiddenMessages: showHidden,
      })
      expect(cache.visibleEntries().map(e => e.message.id)).toEqual(['a1']) // r1 hidden
      setShowHidden(true)
      expect(cache.visibleEntries().map(e => e.message.id)).toEqual(['a1', 'r1'])
      dispose()
    })
  })

  it('reports presence through hasVisibleEntries from visibleEntries()', () => {
    createRoot((dispose) => {
      const visible = createTestClassifiedEntryCache({
        messages: () => [
          assistantText('a1', 1n, 'hi'),
        ],
        showHiddenMessages: () => false,
      })
      expect(visible.hasVisibleEntries()).toBe(true)

      const allHidden = createTestClassifiedEntryCache({
        messages: () => [
          emptyCodexReasoning('r1', 1n, 'span-1'),
        ],
        showHiddenMessages: () => false,
      })
      expect(allHidden.hasVisibleEntries()).toBe(false)
      dispose()
    })
  })

  it('parses span_lines as [] for a well-formed but non-array payload, and as an array when valid', () => {
    createRoot((dispose) => {
      const withSpanLines = (id: string, seq: bigint, spanLines: string): AgentChatMessage => {
        const m = assistantText(id, seq, 'hi')
        m.spanLines = spanLines
        return m
      }
      // JSON.parse succeeds on each of these but only the last is an array. A
      // non-array (object / string / number) must NOT leak through as
      // parsedSpanLines -- downstream reads .length / iterates it as an array, and
      // a string value would otherwise iterate its characters as bogus columns.
      const messages = [
        withSpanLines('obj', 1n, '{"a":1}'),
        withSpanLines('str', 2n, '"hello"'),
        withSpanLines('num', 3n, '5'),
        withSpanLines('arr', 4n, '[null]'),
        // An ARRAY of primitives: passes Array.isArray, but a primitive element
        // would reach classFor (reads .type/.color off it) and render a bogus
        // colorless column -- the per-element filter drops non-object, non-null
        // elements, keeping only the valid object column.
        withSpanLines('prim', 5n, '[5, "x", null, {"type":"add"}]'),
        // Object-shaped junk: a nested array (`typeof [] === 'object'`) and a
        // type-less `{}` both pass a bare `typeof === 'object'` test but still
        // render as junk columns -- only an object carrying a string `type` (the
        // field classFor dispatches on) and the null sentinel survive.
        withSpanLines('junk', 6n, '[[1,2], {}, {"color":1}, null, {"type":"active","color":2,"span_id":"s"}]'),
        // `type` is PRESENT but not a string on each junk element: the column filter
        // dispatches on a STRING `type` (the field classFor reads), so a numeric, null,
        // or boolean `type` is dropped exactly like a missing one. Distinguishes the
        // `typeof type === 'string'` gate from a looser `'type' in el` / truthy check.
        withSpanLines('badtype', 7n, '[{"type":5}, {"type":null}, {"type":true}, {"type":"add"}]'),
      ]
      const cache = createTestClassifiedEntryCache({
        messages: () => messages,
        showHiddenMessages: () => false,
      })
      // Materialize the entries so the cache classifies and parses every row.
      cache.visibleEntries()
      expect(cache.getEntry('obj')?.parsedSpanLines).toEqual([])
      expect(cache.getEntry('str')?.parsedSpanLines).toEqual([])
      expect(cache.getEntry('num')?.parsedSpanLines).toEqual([])
      expect(cache.getEntry('arr')?.parsedSpanLines).toEqual([null])
      expect(cache.getEntry('prim')?.parsedSpanLines).toEqual([
        null,
        { type: 'add' },
      ])
      expect(cache.getEntry('junk')?.parsedSpanLines).toEqual([
        null,
        { type: 'active', color: 2, span_id: 's' },
      ])
      expect(cache.getEntry('badtype')?.parsedSpanLines).toEqual([
        { type: 'add' },
      ])
      dispose()
    })
  })
})

/**
 * Two keys, two questions.
 *
 * The virtualizer asks "must this row be re-measured", which a per-row expand or
 * diff-view toggle answers yes to. The render cache asks "must this row be read
 * again", which the same toggle answers no to. Deriving the second key from the
 * first threw away the row's extracted model, its normalized command body, its Myers
 * diff and its rendered markdown on every click of the expand control.
 */
describe('renderKeyForEntry', () => {
  function entryOf(id: string, seq: bigint, text: string) {
    return createRoot((dispose) => {
      const cache = createTestClassifiedEntryCache({
        messages: () => [
          assistantText(id, seq, text),
        ],
        showHiddenMessages: () => false,
      })
      cache.visibleEntries()
      const entry = cache.getEntry(id)!
      dispose()
      return entry
    })
  }

  it('answers the same key across a UI-version bump, which the height key does not', () => {
    const entry = entryOf('m1', 1n, 'hello')
    expect(renderKeyForEntry(entry)).toBe(renderKeyForEntry(entry))
    expect(heightKeyForEntry(entry, 0)).not.toBe(heightKeyForEntry(entry, 1))
  })

  it('separates two rows by message id, so one row cannot read another\'s cache', () => {
    // Both rows carry the same seq and the same content signals, so the content key
    // alone would collide. The id is what keeps the two caches apart.
    const first = entryOf('m1', 1n, 'hello')
    const second = entryOf('m2', 1n, 'hello')
    expect(renderKeyForEntry(first)).not.toBe(renderKeyForEntry(second))
  })

  it('answers a new key when the row\'s own revision key moves', () => {
    const before = entryOf('m1', 1n, 'hello')
    const after = {
      ...before,
      freshness: { ...before.freshness, revisionKey: `${before.freshness.revisionKey}~request=1:x|1|0|0` },
    }
    expect(renderKeyForEntry(after)).not.toBe(renderKeyForEntry(before))
  })

  it('answers a new key when the child-transcript flag moves', () => {
    const before = entryOf('m1', 1n, 'hello')
    const after = {
      ...before,
      freshness: { ...before.freshness, isChildTranscript: true },
    }
    expect(renderKeyForEntry(after)).not.toBe(renderKeyForEntry(before))
  })

  // A new seq under a stable id is a different message instance -- a reseq, or a
  // notification consolidation -- so the row must be read again.
  it('answers a new key when the message seq moves', () => {
    expect(renderKeyForEntry(entryOf('m1', 2n, 'hello'))).not.toBe(renderKeyForEntry(entryOf('m1', 1n, 'hello')))
  })
})

/** A Claude tool row of span `spanId`: a `tool_use` request, or its `tool_result`. */
function claudeTool(id: string, seq: bigint, spanId: string, side: 'request' | 'result', name = 'Bash') {
  return create(AgentChatMessageSchema, {
    id,
    seq,
    spanId,
    spanType: name,
    source: MessageSource.AGENT,
    agentProvider: AgentProvider.CLAUDE_CODE,
    contentCompression: ContentCompression.NONE,
    content: new TextEncoder().encode(JSON.stringify(side === 'request'
      ? {
          type: 'assistant',
          message: {
            role: 'assistant',
            content: [
              {
                type: 'tool_use',
                id: spanId,
                name,
                input: { command: 'make' },
              },
            ],
          },
        }
      : {
          type: 'user',
          message: {
            role: 'user',
            content: [
              { type: 'tool_result', tool_use_id: spanId, content: 'done' },
            ],
          },
        })),
  })
}

describe('listedRequestSpanKeys', () => {
  /** The span keys that the list counts as request rows over `messages`. */
  function listed(messages: AgentChatMessage[], showHiddenMessages = false): string[] {
    return createRoot((dispose) => {
      try {
        const cache = createClassifiedEntryCache({
          messages: () => messages,
          role: message => message.spanId === ''
            ? 'other'
            : resolvedSpanRole(prepareMessage(message).resolved, message.agentProvider),
          showHiddenMessages: () => showHiddenMessages,
        })
        return [
          ...listedRequestSpanKeys(cache.visibleEntries()),
        ]
      }
      finally {
        dispose()
      }
    })
  }

  it('lists the span of a request row that the list draws', () => {
    expect(listed([
      claudeTool('req', 1n, 'span-1', 'request'),
    ])).toEqual([
      messageSpanKey({ spanId: 'span-1', agentSessionId: '' }),
    ])
  })

  it('lists no span for a result row alone', () => {
    expect(listed([
      claudeTool('res', 1n, 'span-1', 'result'),
    ])).toEqual([])
  })

  // A hidden request draws no request row, so the row of its result draws the request side
  // itself. The debug preference lists the hidden request as its raw payload, which is no
  // request row either.
  it('lists no span for a request that the transcript hides, also under the debug preference', () => {
    const hidden = claudeTool('req', 1n, 'span-1', 'request', 'ToolSearch')
    expect(listed([hidden])).toEqual([])
    expect(listed([hidden], true)).toEqual([])
  })

  it('lists no span for a message of no span', () => {
    expect(listed([
      claudeTool('req', 1n, '', 'request'),
    ])).toEqual([])
  })

  // The span role of a message can change in place, as when a closing copy of the same
  // frame lands. The cached entry holds the role, so the change must rebuild it.
  it('follows a span role that changes in place', () => {
    createRoot((dispose) => {
      const [role, setRole] = createSignal<ToolSpanRole>('request')
      const messages = [
        claudeTool('req', 1n, 'span-1', 'request'),
      ]
      const cache = createClassifiedEntryCache({
        messages: () => messages,
        role: () => role(),
        showHiddenMessages: () => false,
      })
      const before = cache.visibleEntries()[0]!
      expect(before.freshness.role).toBe('request')
      expect([
        ...listedRequestSpanKeys(cache.visibleEntries()),
      ]).toEqual([
        messageSpanKey({ spanId: 'span-1', agentSessionId: '' }),
      ])

      setRole('result')
      const after = cache.visibleEntries()[0]!
      expect(after).not.toBe(before)
      expect(after.freshness.role).toBe('result')
      expect([
        ...listedRequestSpanKeys(cache.visibleEntries()),
      ]).toEqual([])
      dispose()
    })
  })
})

describe('createRequestRowPresence', () => {
  const identity = { spanId: 'span-1', agentSessionId: '' }
  const request = claudeTool('req', 1n, 'span-1', 'request')
  // Claude hides its ToolSearch request, so the transcript draws no request row for it.
  const hiddenRequest = claudeTool('req', 1n, 'span-1', 'request', 'ToolSearch')
  const result = claudeTool('res', 2n, 'span-1', 'result')
  const roleOf = (message: AgentChatMessage): ToolSpanRole => resolvedSpanRole(prepareMessage(message).resolved, message.agentProvider)
  const resolvedOf = (message: AgentChatMessage): ResolvedMessage => {
    const prepared = prepareMessage(message)
    return {
      message,
      original: prepared.original,
      resolved: prepared.resolved,
      revision: {
        id: message.id,
        seq: message.seq,
        contentVersion: 0,
        supplementalRevision: message.supplementalRevision,
      },
    }
  }

  /**
   * The presence over a window of `initial` while the resolver holds `held` as the request
   * of the span, in the window or outside it. Returns the answer for the span, and a
   * setter of the window.
   */
  function presence(initial: AgentChatMessage[], held: AgentChatMessage | undefined, role: (message: AgentChatMessage) => ToolSpanRole = roleOf) {
    return createRoot((dispose) => {
      const [messages, setMessages] = createSignal(initial)
      const heldRequest = held === undefined
        ? undefined
        : resolvedOf(held)
      const cache = createClassifiedEntryCache({
        messages,
        role,
        showHiddenMessages: () => false,
      })
      const drawn = createRequestRowPresence({
        entries: cache.visibleEntries,
        windowEntry: cache.getEntry,
        request: () => heldRequest,
        role,
      })
      return {
        drawn: () => drawn(identity),
        setMessages,
        dispose,
      }
    })
  }

  it('answers yes for a span whose request row the list draws', () => {
    const { drawn, dispose } = presence([request, result], request)
    expect(drawn()).toBe(true)
    dispose()
  })

  it('answers no for a span whose request the window holds and the transcript hides', () => {
    const { drawn, dispose } = presence([hiddenRequest, result], hiddenRequest)
    expect(drawn()).toBe(false)
    dispose()
  })

  it('answers no while the browser holds no request of the span', () => {
    const { drawn, dispose } = presence([result], undefined)
    expect(drawn()).toBe(false)
    dispose()
  })

  // The result row draws the same thing before and after the page of its request loads:
  // it shrank in view when that page arrived.
  it.each([
    { name: 'a request that the transcript draws', held: request, expected: true },
    { name: 'a request that the transcript hides', held: hiddenRequest, expected: false },
  ])('answers for $name outside the window as for one inside it, before and after its page loads', ({ held, expected }) => {
    const { drawn, setMessages, dispose } = presence([result], held)
    expect(drawn()).toBe(expected)
    setMessages([held, result])
    expect(drawn()).toBe(expected)
    dispose()
  })

  it('answers no for a message outside the window whose span role is not request', () => {
    const { drawn, dispose } = presence([result], request, message => message.id === request.id
      ? 'other'
      : roleOf(message))
    expect(drawn()).toBe(false)
    dispose()
  })
})
