import type { ParsedMessageContent } from './messageParser'
import type { ContextUsageInfo } from '~/models/agentSession'
import { describe, expect, it } from 'vitest'
import { NOTIFICATION_THREAD_TYPE } from '~/generated/contracts/worker-vocab'
import { ContentCompression, MessageCompletion, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import {
  extractContextUsage,
  extractPlanFilePath,
  extractPlanUpdated,
  extractResultMetadata,
  extractSettingsChanges,
  getInnerMessage,
  getInnerMessageType,
  messageUsage,
  normalizeContextUsage,
  parseMessageContent,
  todosToMarkdown,
} from './messageParser'

/** Build a mock AgentChatMessage with the given JSON content (uncompressed). */
function makeMsg(source: MessageSource, content: unknown, opts?: { seq?: bigint, spanId?: string, spanType?: string }) {
  return makeMessage({
    source,
    content: rawContent(content),
    // Partial<> rejects an explicit undefined option. Omit the option when its value is absent.
    ...(opts?.seq === undefined
      ? {}
      : { seq: opts.seq }),
    ...(opts?.spanId === undefined
      ? {}
      : { spanId: opts.spanId }),
    ...(opts?.spanType === undefined
      ? {}
      : { spanType: opts.spanType }),
  })
}

/** Wrap inner messages in a notification-thread wrapper envelope. */
function wrap(...messages: unknown[]): { type: typeof NOTIFICATION_THREAD_TYPE, old_seqs: number[], messages: unknown[] } {
  return { type: NOTIFICATION_THREAD_TYPE, old_seqs: [], messages }
}

// ---------------------------------------------------------------------------
// parseMessageContent
// ---------------------------------------------------------------------------

describe('parseMessageContent', () => {
  it('keeps native session identity in neutral metadata without changing provider bytes', () => {
    const original = { type: 'native-result', output: 'native output' }
    const message = makeMessage({
      content: rawContent(original),
      agentSessionId: 'native-current-session',
    })
    const result = parseMessageContent(message)
    expect(result.agentSessionId).toBe('native-current-session')
    expect(result.parentObject).toEqual(original)
    expect(result.rawText).toBe(JSON.stringify(original))
    expect(parseMessageContent(message)).toBe(result)
  })

  it('keeps the Worker session column separate from a foreign provider session field', () => {
    const original = { type: 'native-result', agentSessionId: 'foreign-provider-session' }
    const result = parseMessageContent(makeMessage({
      content: rawContent(original),
      agentSessionId: 'native-current-session',
    }))
    expect(result.agentSessionId).toBe('native-current-session')
    expect(result.parentObject).toEqual(original)
  })

  it('keeps an empty or unreadable message session without inventing a provider identity', () => {
    for (const content of [
      new TextEncoder().encode('{invalid'),
      new Uint8Array([0xFF, 0xFE]),
    ]) {
      const result = parseMessageContent(makeMessage({ content, agentSessionId: '' }))
      expect(result.agentSessionId).toBe('')
      expect(result.parentObject).toBeUndefined()
    }
  })

  it('keeps typed completion when provider JSON is invalid', () => {
    const content = new TextEncoder().encode('{unfinished')
    const result = parseMessageContent(makeMessage({ content, completion: MessageCompletion.INTERRUPTED }))
    expect(result.rawText).toBe('{unfinished')
    expect(result.parentObject).toBeUndefined()
    expect(result.completion).toBe(MessageCompletion.INTERRUPTED)
  })

  it('separates typed completion from a provider field with the same name', () => {
    const original = {
      _leapmux: { completion: 'complete' },
      completion: 'provider-specific',
    }
    const result = parseMessageContent(makeMessage({
      content: rawContent(original),
      completion: MessageCompletion.ERROR,
    }))
    expect(result.completion).toBe(MessageCompletion.ERROR)
    expect(result.parentObject).toEqual(original)
  })

  it('keeps original and supplemental JSON in separate fields', () => {
    const original = {
      type: 'tool_call',
      supplemental_content: { native: true },
      _leapmux: 'native',
    }
    const supplemental = {
      rawInput: { command: 'npm test' },
    }
    const result = parseMessageContent(makeMessage({
      content: rawContent(original),
      supplementalContent: rawContent({
        provider: supplemental,
        metadata: { duration_ms: 0 },
      }),
    }))
    expect(result.topLevel).toEqual(original)
    expect(result.parentObject).toEqual(original)
    expect(result.rawText).toBe(JSON.stringify(original))
    expect(result.supplementalContent).toEqual(supplemental)
    expect(result.messageMetadata).toEqual({ duration_ms: 0 })
  })

  it('retains received opaque metadata without interpreting its encoded fields', () => {
    const original = {
      type: 'notification_thread',
      old_seqs: [],
      messages: [
        { type: 'system', text: 'Visible notice' },
      ],
    }
    const records = [
      {
        label: 'opaque:zero',
        data_base64: '/wB7IndpZGUiOjkwMDcxOTkyNTQ3NDA5OTN9',
        extra_base64: 'AAE=',
        empty_base64: '',
        status: 4,
        retained: true,
      },
      {
        label: '',
        data_base64: '',
        extra_base64: '',
        empty_base64: 'eyJkdXJhdGlvbl9tcyI6MH0=',
        retained: false,
      },
    ]
    const provider = { notification_entries: 'Provider field', recovered: true }
    const supplement = {
      provider,
      metadata: { duration_ms: 0, opaque_records: records },
    }
    const message = makeMessage({
      content: rawContent(original),
      supplementalContent: rawContent(supplement),
    })
    const result = parseMessageContent(message)
    expect(result.rawText).toBe(JSON.stringify(original))
    expect(result.wrapper?.messages).toEqual(original.messages)
    expect(result.supplementalContent).toEqual(provider)
    expect(result.messageMetadata).toEqual(supplement.metadata)
    expect(result.supplementalRawText).toBe(JSON.stringify(supplement))
    expect(extractPlanFilePath(result)).toBeUndefined()
    expect(extractContextUsage(result, () => null)).toBeNull()
  })

  it('keeps an unknown metadata array without interpreting its fields', () => {
    const original = {
      type: 'assistant',
      message: { content: [] },
    }
    const metadata = {
      opaque_records: [
        { encoded_value: 'This is unknown metadata.' },
      ],
    }
    const message = makeMessage({
      content: rawContent(original),
      supplementalContent: rawContent({ metadata }),
    })
    const result = parseMessageContent(message)
    expect(result.parentObject).toEqual(original)
    expect(result.messageMetadata).toEqual(metadata)
    expect(result.supplementalContent).toBeUndefined()
  })

  it('preserves the original when supplemental JSON is invalid', () => {
    const original = { content: 'Original text' }
    const result = parseMessageContent(makeMessage({
      content: rawContent(original),
      supplementalContent: new TextEncoder().encode('{invalid'),
    }))
    expect(result.parentObject).toEqual(original)
    expect(result.supplementalContent).toBeUndefined()
    expect(result.supplementalRawText).toBe('{invalid')
  })

  it('preserves the original when supplemental compression is invalid', () => {
    const original = { content: 'Original text' }
    const message = makeMessage({
      content: rawContent(original),
      supplementalContent: new Uint8Array([1, 2, 3]),
      supplementalContentCompression: ContentCompression.ZSTD,
    })
    expect(parseMessageContent(message).parentObject).toEqual(original)
  })

  it('retains a byte order mark in the original text', () => {
    const original = '\uFEFF{"content":"Native text"}'
    const message = makeMessage({
      content: new TextEncoder().encode(original),
    })
    expect(parseMessageContent(message).rawText).toBe(original)
  })

  it('reports invalid original text encoding without replacing its bytes', () => {
    const message = makeMessage({
      content: new Uint8Array([0xFF, 0xFE]),
    })
    const parsed = parseMessageContent(message)
    expect(parsed.contentDecodeFailed).toBe(true)
    expect(message.content).toEqual(new Uint8Array([0xFF, 0xFE]))
  })

  it('keeps the original readable when supplemental text encoding is invalid', () => {
    const original = { content: 'Native text' }
    const message = makeMessage({
      content: rawContent(original),
      supplementalContent: new Uint8Array([0xFF, 0xFE]),
    })
    const parsed = parseMessageContent(message)
    expect(parsed.parentObject).toEqual(original)
    expect(parsed.supplementalRawText).toBeUndefined()
    expect(parsed.supplementalContent).toBeUndefined()
  })

  it('parses LEAPMUX notification wrapper content', () => {
    const inner = { type: 'settings_changed', changes: {} }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(inner))
    const result = parseMessageContent(msg)

    expect(result.wrapper).not.toBeNull()
    expect(result.parentObject).toEqual(inner)
    expect(result.rawText).toBeTruthy()
  })

  it('parses AGENT-source notification wrapper content (e.g. api_retry)', () => {
    const inner = {
      type: 'system',
      subtype: 'api_retry',
      attempt: 2,
      max_retries: 10,
    }
    const msg = makeMsg(MessageSource.AGENT, wrap(inner))
    const result = parseMessageContent(msg)

    expect(result.wrapper).not.toBeNull()
    expect(result.wrapper!.messages).toEqual([inner])
    expect(result.parentObject).toEqual(inner)
  })

  it('handles empty LEAPMUX wrapper messages array', () => {
    const msg = makeMsg(MessageSource.LEAPMUX, wrap())
    const result = parseMessageContent(msg)

    expect(result.wrapper).not.toBeNull()
    expect(result.parentObject).toBeUndefined()
  })

  it('parses raw content for non-LEAPMUX messages', () => {
    const content = {
      type: 'assistant',
      message: { content: [] },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = parseMessageContent(msg)

    expect(result.wrapper).toBeNull()
    expect(result.parentObject).toEqual(content)
    expect(result.topLevel).toEqual(content)
  })

  it('parses unwrapped LEAPMUX content (e.g. agent_session_info)', () => {
    const content = { type: 'agent_session_info', info: {} }
    const msg = makeMsg(MessageSource.LEAPMUX, content)
    const result = parseMessageContent(msg)

    expect(result.wrapper).toBeNull()
    expect(result.parentObject).toEqual(content)
    expect(result.topLevel).toEqual(content)
  })

  it('returns safe defaults for invalid JSON', () => {
    const msg = makeMessage({
      content: new TextEncoder().encode('not json'),
    })
    const result = parseMessageContent(msg)

    expect(result.rawText).toBe('not json')
    expect(result.topLevel).toBeNull()
    expect(result.parentObject).toBeUndefined()
  })

  it('returns safe defaults for empty content', () => {
    const msg = makeMessage({
      content: new Uint8Array(),
    })
    const result = parseMessageContent(msg)

    // An empty Uint8Array decodes to an empty string. JSON.parse rejects it, so topLevel remains null.
    expect(result.rawText).toBe('')
    expect(result.topLevel).toBeNull()
    expect(result.parentObject).toBeUndefined()
  })
})

// ---------------------------------------------------------------------------
// getInnerMessage / getInnerMessageType
// ---------------------------------------------------------------------------

describe('getInnerMessage', () => {
  it('returns parentObject for LEAPMUX notification wrapper', () => {
    const inner = { type: 'settings_changed', changes: {} }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(inner))
    const parsed = parseMessageContent(msg)

    expect(getInnerMessage(parsed)).toEqual(inner)
  })

  it('returns topLevel for raw content', () => {
    const content = { type: 'assistant', message: {} }
    const msg = makeMsg(MessageSource.AGENT, content)
    const parsed = parseMessageContent(msg)

    expect(getInnerMessage(parsed)).toEqual(content)
  })
})

describe('getInnerMessageType', () => {
  it('returns type from raw content', () => {
    const msg = makeMsg(MessageSource.AGENT, { type: 'assistant' })
    expect(getInnerMessageType(parseMessageContent(msg))).toBe('assistant')
  })

  it('returns type from LEAPMUX content', () => {
    const msg = makeMsg(MessageSource.LEAPMUX, { type: 'rate_limit' })
    expect(getInnerMessageType(parseMessageContent(msg))).toBe('rate_limit')
  })

  it('returns undefined when no type', () => {
    const msg = makeMsg(MessageSource.AGENT, { message: {} })
    expect(getInnerMessageType(parseMessageContent(msg))).toBeUndefined()
  })
})

// ---------------------------------------------------------------------------
// messageUsage: the neutral message.usage accessor that Claude and Pi both read.
// ---------------------------------------------------------------------------

describe('messageUsage', () => {
  const usageOf = (content: unknown) => messageUsage(parseMessageContent(makeMsg(MessageSource.AGENT, content)))

  it('returns the raw usage bag when message.usage is present', () => {
    expect(usageOf({
      type: 'assistant',
      message: {
        usage: { input_tokens: 42 },
      },
    })).toEqual({ input_tokens: 42 })
  })

  it('returns undefined when the message carries no usage', () => {
    expect(usageOf({ type: 'assistant', message: {} })).toBeUndefined()
  })

  it('returns undefined when there is no message field at all', () => {
    expect(usageOf({ type: 'assistant' })).toBeUndefined()
  })

  it('returns undefined when message is not an object (the isObject guard)', () => {
    // A non-object message, such as a string, must not make the usage read throw.
    expect(usageOf({ type: 'assistant', message: 'not-an-object' })).toBeUndefined()
  })
})

// ---------------------------------------------------------------------------
// extractContextUsage
// ---------------------------------------------------------------------------

describe('extractContextUsage', () => {
  // The fallback models the provider hook. Each provider's tests check its native usage fields.
// These tests check the neutral extractor.

  const stubFallback = (parsed: ParsedMessageContent): ContextUsageInfo | null => {
    const usage = messageUsage(parsed)
    if (!usage || typeof usage.input_tokens !== 'number')
      return null
    return { inputTokens: usage.input_tokens, cacheCreationInputTokens: 0, cacheReadInputTokens: 0 }
  }
  // The neutral cost / normalized-context_usage path with no provider usage shape. The callback is
  // required, so a caller with no provider fallback passes this explicitly.
  const noProviderUsage = (): ContextUsageInfo | null => null

  it('extracts cost and delegates the raw message.usage to the provider fallback', () => {
    const content = {
      type: 'assistant',
      total_cost_usd: 0.05,
      message: {
        usage: { input_tokens: 1000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractContextUsage(parseMessageContent(msg), stubFallback)

    expect(result).toEqual({
      totalCostUsd: 0.05,
      contextUsage: {
        inputTokens: 1000,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
      },
    })
  })

  it('extracts only cost when no token info', () => {
    const content = {
      type: 'assistant',
      total_cost_usd: 0.01,
      message: { usage: {} },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractContextUsage(parseMessageContent(msg), noProviderUsage)
    expect(result).toEqual({ totalCostUsd: 0.01 })
  })

  it('returns null when no usage field', () => {
    const content = { type: 'assistant', message: {} }
    const msg = makeMsg(MessageSource.AGENT, content)
    expect(extractContextUsage(parseMessageContent(msg), noProviderUsage)).toBeNull()
  })

  it('extracts normalized Pi usage and cumulative cost from augmented message_end', () => {
    const content = {
      type: 'message_end',
      total_cost_usd: 0.12,
      context_usage: {
        input_tokens: 100,
        cache_creation_input_tokens: 5,
        cache_read_input_tokens: 20,
        output_tokens: 10,
        context_window: 200000,
      },
      message: {
        role: 'assistant',
        usage: {
          input: 100,
          output: 10,
          cacheRead: 20,
          cacheWrite: 5,
          totalTokens: 130,
        },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractContextUsage(parseMessageContent(msg), noProviderUsage)

    expect(result).toEqual({
      totalCostUsd: 0.12,
      contextUsage: {
        inputTokens: 100,
        cacheCreationInputTokens: 5,
        cacheReadInputTokens: 20,
        outputTokens: 10,
        contextWindow: 200000,
      },
    })
  })

  it('extracts a normalized reading that states the fill alone', () => {
    const msg = makeMsg(MessageSource.AGENT, {
      type: 'assistant',
      context_usage: { usage_percent: 3.5 },
    })
    expect(extractContextUsage(parseMessageContent(msg), noProviderUsage)).toEqual({
      contextUsage: {
        inputTokens: 0,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        usagePercent: 3.5,
      },
    })
  })

  it('keeps a stated zero percentage and drops a percentage that is no reading', () => {
    const zero = makeMsg(MessageSource.AGENT, {
      type: 'assistant',
      context_usage: { usage_percent: 0 },
    })
    expect(extractContextUsage(parseMessageContent(zero), noProviderUsage)?.contextUsage?.usagePercent).toBe(0)
    for (const value of [-1, 'full', null]) {
      const msg = makeMsg(MessageSource.AGENT, {
        type: 'assistant',
        context_usage: { usage_percent: value },
      })
      expect(extractContextUsage(parseMessageContent(msg), noProviderUsage), String(value)).toBeNull()
    }
  })

  it('keeps the percentage beside a token count', () => {
    // The parser retains the token count and percentage. The meter gives the token count priority.
    const msg = makeMsg(MessageSource.AGENT, {
      type: 'assistant',
      context_usage: { input_tokens: 10, context_window: 100, usage_percent: 40 },
    })
    expect(extractContextUsage(parseMessageContent(msg), noProviderUsage)).toEqual({
      contextUsage: {
        inputTokens: 10,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        contextWindow: 100,
        usagePercent: 40,
      },
    })
  })

  it('drops a percentage that is no reading and keeps the token count beside it', () => {
    const msg = makeMsg(MessageSource.AGENT, {
      type: 'assistant',
      context_usage: { input_tokens: 10, usage_percent: -1 },
    })
    const usage = extractContextUsage(parseMessageContent(msg), noProviderUsage)?.contextUsage
    expect(usage).toEqual({ inputTokens: 10, cacheCreationInputTokens: 0, cacheReadInputTokens: 0 })
    // Omit the key instead of writing undefined because the store compares key counts.
    expect(Object.keys(usage ?? {})).not.toContain('usagePercent')
  })

  it('keeps a percentage past the whole window for the meter to cap', () => {
    const msg = makeMsg(MessageSource.AGENT, {
      type: 'assistant',
      context_usage: { usage_percent: 250 },
    })
    expect(extractContextUsage(parseMessageContent(msg), noProviderUsage)?.contextUsage?.usagePercent).toBe(250)
  })

  it('skips the provider fallback when a backend-normalized context_usage is present', () => {
    // Use normalized context usage when it exists. Never call the provider fallback for that
    // payload.

    const content = {
      type: 'message_end',
      context_usage: { input_tokens: 100, cache_read_input_tokens: 20 },
      message: {
        role: 'assistant',
        usage: { input: 999 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractContextUsage(parseMessageContent(msg), () => {
      throw new Error('fallback must not be called when normalized context_usage exists')
    })

    expect(result?.contextUsage).toEqual({
      inputTokens: 100,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 20,
    })
  })

  it('returns null for subagent messages with parent_tool_use_id', () => {
    const content = {
      type: 'assistant',
      parent_tool_use_id: 'toolu_abc123',
      total_cost_usd: 0.03,
      message: {
        usage: {
          input_tokens: 500,
          cache_creation_input_tokens: 0,
          cache_read_input_tokens: 100,
        },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    expect(extractContextUsage(parseMessageContent(msg), noProviderUsage)).toBeNull()
  })
})

// ---------------------------------------------------------------------------
// extractResultMetadata
// ---------------------------------------------------------------------------

/*
 * Read only the session metadata that a turn end supplies:
 * - The context window.
 * - The normalized usage.
 * - The running cost.
 * The visible divider row owns the turn totals:
 * - num_tool_uses.
 * - total_cost_usd.
 * - duration_ms.
 * dividerMetaFromMessage supplies those totals to the visible row.
 */
describe('extractResultMetadata', () => {
  it('extracts contextWindow and cost', () => {
    const content = {
      type: 'result',
      subtype: 'turn_end',
      total_cost_usd: 0.10,
      modelUsage: {
        'claude-sonnet': { contextWindow: 200000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractResultMetadata(parseMessageContent(msg), undefined)

    expect(result).toEqual({
      contextWindow: 200000,
      totalCostUsd: 0.10,
    })
  })

  it('extracts normalized context usage from augmented Pi agent_end', () => {
    const content = {
      type: 'agent_end',
      total_cost_usd: 0.42,
      context_usage: {
        input_tokens: 0,
        cache_creation_input_tokens: 0,
        cache_read_input_tokens: 0,
        output_tokens: 0,
        context_tokens: 60000,
        context_window: 200000,
      },
      messages: [],
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractResultMetadata(parseMessageContent(msg), undefined)

    expect(result).toEqual({
      contextUsage: {
        inputTokens: 0,
        cacheCreationInputTokens: 0,
        cacheReadInputTokens: 0,
        outputTokens: 0,
        contextTokens: 60000,
        contextWindow: 200000,
      },
      totalCostUsd: 0.42,
    })
  })

  it('selects primary model contextWindow when modelUsage includes multiple models', () => {
    const content = {
      type: 'result',
      subtype: 'turn_end',
      modelUsage: {
        'claude-haiku-4-5-20251001': { contextWindow: 200000 },
        'claude-opus-4-6[1m]': { contextWindow: 1000000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractResultMetadata(parseMessageContent(msg), 'opus[1m]')

    expect(result).toEqual({
      contextWindow: 1000000,
    })
  })

  it('matches bracket variants exactly when primary model has no suffix', () => {
    const content = {
      type: 'result',
      subtype: 'turn_end',
      modelUsage: {
        'claude-opus-4-6[1m]': { contextWindow: 1000000 },
        'claude-opus-4-6-20251001': { contextWindow: 200000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractResultMetadata(parseMessageContent(msg), 'opus')

    expect(result).toEqual({
      contextWindow: 200000,
    })
  })

  it('falls back to max contextWindow when primary model is missing from modelUsage', () => {
    const content = {
      type: 'result',
      subtype: 'turn_end',
      modelUsage: {
        'claude-haiku-4-5-20251001': { contextWindow: 200000 },
        'claude-opus-4-6[1m]': { contextWindow: 1000000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    const result = extractResultMetadata(parseMessageContent(msg), 'sonnet')

    expect(result).toEqual({
      contextWindow: 1000000,
    })
  })

  it('returns null for empty inner message', () => {
    const msg = makeMsg(MessageSource.AGENT, {})
    expect(extractResultMetadata(parseMessageContent(msg), undefined)).toBeNull()
  })

  it('answers null when the frame carries no session metadata', () => {
    const content = { type: 'result', subtype: 'turn_end' }
    const msg = makeMsg(MessageSource.AGENT, content)
    expect(extractResultMetadata(parseMessageContent(msg), undefined)).toBeNull()
  })

  it('returns null for subagent results with parent_tool_use_id', () => {
    const content = {
      type: 'result',
      subtype: 'turn_end',
      parent_tool_use_id: 'toolu_abc123',
      total_cost_usd: 0.05,
      modelUsage: {
        'claude-sonnet': { contextWindow: 200000 },
      },
    }
    const msg = makeMsg(MessageSource.AGENT, content)
    expect(extractResultMetadata(parseMessageContent(msg), undefined)).toBeNull()
  })
})

// ---------------------------------------------------------------------------
// extractSettingsChanges
// ---------------------------------------------------------------------------

describe('extractSettingsChanges', () => {
  it('extracts settings changes', () => {
    const content = {
      type: 'settings_changed',
      changes: {
        permissionMode: { old: 'default', new: 'plan' },
      },
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    const result = extractSettingsChanges(parseMessageContent(msg))

    expect(result).toEqual({
      permissionMode: { old: 'default', new: 'plan' },
    })
  })

  it('returns null for non-settings_changed type', () => {
    const content = { type: 'rate_limit', changes: {} }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractSettingsChanges(parseMessageContent(msg))).toBeNull()
  })

  it('returns null when changes is missing', () => {
    const content = { type: 'settings_changed' }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractSettingsChanges(parseMessageContent(msg))).toBeNull()
  })
})

// ---------------------------------------------------------------------------
// extractPlanUpdated
// ---------------------------------------------------------------------------

describe('extractPlanUpdated', () => {
  it('extracts payload from a wrapped plan_updated message', () => {
    const content = {
      type: 'plan_updated',
      plan_title: 'Add authentication',
      plan_file_path: '/plans/auth.md',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanUpdated(parseMessageContent(msg))).toEqual({
      planTitle: 'Add authentication',
      planFilePath: '/plans/auth.md',
      updateAgentTitle: false,
    })
  })

  it('preserves update_agent_title:true when the auto-rename branch fired', () => {
    const content = {
      type: 'plan_updated',
      plan_title: 'Auth Refactor',
      plan_file_path: '/plans/auth.md',
      update_agent_title: true,
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    const got = extractPlanUpdated(parseMessageContent(msg))
    expect(got?.updateAgentTitle).toBe(true)
  })

  it('returns the most recent plan_updated entry in a consolidated thread', () => {
    const earlier = { type: 'plan_updated', plan_title: 'old', plan_file_path: '/plans/old.md' }
    const later = { type: 'plan_updated', plan_title: 'new', plan_file_path: '/plans/new.md' }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(earlier, later))
    const got = extractPlanUpdated(parseMessageContent(msg))
    expect(got?.planTitle).toBe('new')
    expect(got?.planFilePath).toBe('/plans/new.md')
  })

  it('extracts payload from an unwrapped plan_updated notification', () => {
    const content = {
      type: 'plan_updated',
      plan_title: 'Unwrapped',
      plan_file_path: '/plans/u.md',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, content)
    const got = extractPlanUpdated(parseMessageContent(msg))
    expect(got?.planTitle).toBe('Unwrapped')
    expect(got?.planFilePath).toBe('/plans/u.md')
  })

  it('returns undefined for non-plan_updated messages', () => {
    const content = { type: 'settings_changed', plan_title: 'Not a plan update' }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanUpdated(parseMessageContent(msg))).toBeUndefined()
  })

  it('returns the payload even when fields are empty strings, leaving consumer to decide', () => {
    const content = { type: 'plan_updated', plan_title: '', plan_file_path: '' }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanUpdated(parseMessageContent(msg))).toEqual({
      planTitle: '',
      planFilePath: '',
      updateAgentTitle: false,
    })
  })

  it('coerces a non-boolean update_agent_title to false', () => {
    const content = {
      type: 'plan_updated',
      plan_title: 't',
      plan_file_path: '/p.md',
      update_agent_title: 'truthy-but-not-true',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanUpdated(parseMessageContent(msg))?.updateAgentTitle).toBe(false)
  })
})

// ---------------------------------------------------------------------------
// extractPlanFilePath
// ---------------------------------------------------------------------------

describe('extractPlanFilePath', () => {
  it('extracts plan file path from wrapped plan_execution message', () => {
    const content = {
      type: 'plan_execution',
      plan_file_path: '/home/user/.claude/plans/plan.md',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanFilePath(parseMessageContent(msg))).toBe('/home/user/.claude/plans/plan.md')
  })

  it('extracts plan file path from wrapped thread with multiple messages', () => {
    const ccMsg = { type: 'context_cleared' }
    const peMsg = {
      type: 'plan_execution',
      plan_file_path: '/path/to/plan.md',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(ccMsg, peMsg))
    expect(extractPlanFilePath(parseMessageContent(msg))).toBe('/path/to/plan.md')
  })

  it('extracts plan file path from unwrapped plan_execution message', () => {
    const content = {
      type: 'plan_execution',
      plan_file_path: '/path/plan.md',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, content)
    expect(extractPlanFilePath(parseMessageContent(msg))).toBe('/path/plan.md')
  })

  it('returns undefined when plan_file_path is empty', () => {
    const content = {
      type: 'plan_execution',
      plan_file_path: '',
    }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanFilePath(parseMessageContent(msg))).toBeUndefined()
  })

  it('returns undefined for non-plan_execution messages', () => {
    const content = { type: 'context_cleared' }
    const msg = makeMsg(MessageSource.LEAPMUX, wrap(content))
    expect(extractPlanFilePath(parseMessageContent(msg))).toBeUndefined()
  })
})

describe('normalizeContextUsage', () => {
  it.each([
    'input_tokens',
    'cache_creation_input_tokens',
    'cache_read_input_tokens',
    'output_tokens',
    'context_tokens',
  ])('preserves an explicit zero %s', (key) => {
    expect(normalizeContextUsage({ [key]: 0 })).toMatchObject({ inputTokens: 0, cacheCreationInputTokens: 0, cacheReadInputTokens: 0 })
  })

  it('preserves the complete native Amp zero reading', () => {
    expect(normalizeContextUsage({
      input_tokens: 0,
      cache_creation_input_tokens: 0,
      cache_read_input_tokens: 0,
      output_tokens: 0,
      context_tokens: 0,
    })).toEqual({
      inputTokens: 0,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
      outputTokens: 0,
      contextTokens: 0,
    })
  })

  it.each([
    {},
    { context_window: 200000 },
    { input_tokens: -1 },
    { input_tokens: Number.NaN },
    { context_tokens: Number.POSITIVE_INFINITY },
    { output_tokens: null },
    { input_tokens: '0' },
  ])('does not invent a reading from %j', (raw) => {
    expect(normalizeContextUsage(raw)).toBeUndefined()
  })
})

describe('todosToMarkdown', () => {
  it('formats each status with its markdown marker', () => {
    expect(todosToMarkdown([
      { status: 'completed', content: 'Inspect stack' },
      { status: 'in_progress', content: 'Rebase branches' },
      { status: 'failed', content: 'Verify build' },
      { status: 'skipped', content: 'Optional cleanup' },
      { status: 'deleted', content: 'Removed item' },
      { status: 'blocked', content: 'Waiting on review' },
      { status: 'pending', content: 'Push branch' },
    ])).toBe([
      '- [x] Inspect stack',
      '- [~] Rebase branches',
      '- [!] Verify build',
      '- [-] Optional cleanup',
      '- [-] ~~Removed item~~',
      '- [ ] Waiting on review',
      '- [ ] Push branch',
    ].join('\n'))
  })

  it('returns an empty string for an empty list', () => {
    expect(todosToMarkdown([])).toBe('')
  })
})
