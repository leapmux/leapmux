import type { TimelineEntry } from './landmark'
import type { LabelRequest, LabelSources, LandmarkLabelCache, MessageLookup } from './landmarkLabels'
import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import type { RecordedControlAnswer } from '~/test-support/messageFactory'
import { create } from '@bufbuild/protobuf'
import { createComputed, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { MESSAGE_SUPPLEMENT_FIELD } from '~/generated/contracts/worker-vocab'
import { ControlDecisionSchema, ControlPromptSchema, PermissionOptionKind } from '~/generated/proto/leapmux/v1/agent_control_pb'
import {
  AgentChatMessageSchema,
  AgentProvider,
  AvailableOptionGroupSchema,
  ContentCompression,
  LandmarkKind,
  MessageCompletion,
  MessageSource,
} from '~/generated/proto/leapmux/v1/agent_pb'
import { clearSettingsLabelCache, updateSettingsLabelCache } from '~/lib/settingsLabelCache'
import { makeControlResponseMessage } from '~/test-support/messageFactory'
import * as registry from '../providers/registry'
import { prepareChatRow } from '../rowPreparation'
import {
  createLandmarkLabelCache,
  labelRequestsFor,
  MAX_LABEL_CACHE_ENTRIES_PER_AGENT,
  messageLabelText,
  TURN_END_LABEL_PRECEDING_ROWS,
  turnEndLabelText,
} from './landmarkLabels'
// Register provider plugins so messageLabelText can resolve rows.
import '~/components/chat/providers'

function savedPermission(optionId: string, feedback = ''): RecordedControlAnswer {
  return {
    prompt: create(ControlPromptSchema, {
      kind: {
        case: 'permission',
        value: {
          options: [
            { optionId: 'accept', kind: PermissionOptionKind.ALLOW_ONCE, name: 'Allow' },
            { optionId: 'deny', kind: PermissionOptionKind.REJECT_ONCE, name: 'Deny' },
          ],
        },
      },
    }),
    decision: create(ControlDecisionSchema, {
      kind: {
        case: 'permission',
        value: { optionId, feedback },
      },
    }),
  }
}

function throwingPlugin(): NonNullable<ReturnType<typeof registry.pluginFor>> {
  const plugin = registry.pluginFor(AgentProvider.CLAUDE_CODE)
  if (!plugin)
    throw new Error('the Claude test needs a registered plugin')
  return {
    ...plugin,
    transcript: {
      ...plugin.transcript,
      classify() { throw new Error('boom') },
    },
  }
}

function withThrowingPlugin(body: () => void): void {
  const plugin = throwingPlugin()
  const spy = vi.spyOn(registry, 'pluginFor').mockReturnValue(plugin)
  try {
    body()
  }
  finally {
    spy.mockRestore()
  }
}

function userMessage(seq: bigint, text: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: `m${seq}`,
    source: MessageSource.USER,
    content: new TextEncoder().encode(JSON.stringify({ content: text })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

function agentTextMessage(seq: bigint, text: string): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: `m${seq}`,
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

function agentToolMessage(seq: bigint): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: `m${seq}`,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: `tu-${seq}`,
            name: 'Bash',
            input: { command: 'ls' },
          },
        ],
      },
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

function turnEndMessage(seq: bigint, completion = MessageCompletion.COMPLETE): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: `m${seq}`,
    source: MessageSource.AGENT,
    content: new TextEncoder().encode(JSON.stringify({
      type: 'result',
      subtype: 'success',
      is_error: false,
      duration_ms: 1500,
    })),
    contentCompression: ContentCompression.NONE,
    seq,
    landmarkKind: LandmarkKind.TURN_END,
    completion,
    agentProvider: AgentProvider.CLAUDE_CODE,
  })
}

function messageOf(content: Record<string, unknown>, agentProvider = AgentProvider.CLAUDE_CODE, source = MessageSource.USER): AgentChatMessage {
  return create(AgentChatMessageSchema, {
    id: 'm1',
    source,
    content: new TextEncoder().encode(JSON.stringify(content)),
    contentCompression: ContentCompression.NONE,
    seq: 5n,
    agentProvider,
  })
}

function req(seq: bigint, kind = LandmarkKind.USER_MESSAGE, floorSeq = 0n): LabelRequest {
  return { seq, kind, floorSeq }
}

function sourcesOf(overrides: Partial<LabelSources> = {}): LabelSources {
  return {
    peek: () => undefined,
    loadedEndingAt: () => undefined,
    fetchMessages: vi.fn(async (lookups: MessageLookup[]) => ({ messages: [], servedLookups: lookups.length })),
    ...overrides,
  }
}

function resolvedOf(message: AgentChatMessage, contentVersion = 0) {
  return {
    message,
    original: undefined,
    resolved: undefined,
    revision: {
      id: message.id,
      seq: message.seq,
      contentVersion,
      supplementalRevision: message.supplementalRevision,
    },
  } as unknown as NonNullable<ReturnType<LabelSources['peek']>>
}

let cache: LandmarkLabelCache = createLandmarkLabelCache()

beforeEach(() => {
  cache = createLandmarkLabelCache()
})

afterEach(() => {
  clearSettingsLabelCache()
})

describe('messageLabelText', () => {
  it('keeps text that ended with no known outcome in the label', () => {
    const message = messageOf({
      type: 'assembled_message',
      kind: 'text',
      text: 'Native partial text',
      completion: 'finished',
    }, AgentProvider.CLAUDE_CODE, MessageSource.AGENT)
    message.completion = MessageCompletion.FINISHED
    expect(messageLabelText(message)).toBe('Native partial text\n\nText ended without a known outcome.')
  })

  it('resolves a user message through its provider plugin', () => {
    expect(messageLabelText(messageOf({ content: 'jump here' }))).toBe('jump here')
  })

  it('reads the supplemental half of an ACP tool row', () => {
    const frame = {
      sessionUpdate: 'tool_call_update',
      toolCallId: 'c1',
      status: 'completed',
      kind: 'execute',
      title: 'Run',
      rawInput: { command: 'bun test' },
      content: [
        { type: 'terminal', terminalId: 't-1' },
      ],
    }
    const message = create(AgentChatMessageSchema, {
      id: 'm1',
      source: MessageSource.AGENT,
      seq: 5n,
      agentProvider: AgentProvider.GROK_BUILD,
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify(frame)),
      supplementalContent: new TextEncoder().encode(JSON.stringify({
        provider: {
          sessionUpdate: 'tool_call_update',
          toolCallId: 'c1',
          status: 'completed',
          terminals: {
            't-1': { output: 'build ok', exitCode: 0 },
          },
        },
      })),
    })
    expect(messageLabelText(message)).toContain('build ok')
  })

  it('resolves a persisted control response to the words of its decision', () => {
    const row = makeControlResponseMessage(AgentProvider.CODEX, {
      jsonrpc: '2.0',
      id: 7,
      result: { decision: 'accept' },
    }, { method: 'item/commandExecution/requestApproval' }, savedPermission('accept'))
    expect(messageLabelText(row)).toBe('Allow')
  })

  it('resolves the reason of a refusal to its feedback preview', () => {
    const row = makeControlResponseMessage(AgentProvider.CLAUDE_CODE, {
      type: 'control_response',
      response: {
        request_id: 'r',
        response: { behavior: 'deny', message: 'use ripgrep instead' },
      },
    }, {
      request: { tool_name: 'Bash' },
    }, savedPermission('deny', 'use ripgrep instead'))
    expect(messageLabelText(row)).toBe('Sent feedback:\nuse ripgrep instead')
  })

  it('resolves a message that states only files to their names', () => {
    expect(messageLabelText(messageOf({
      content: '',
      attachments: [
        { filename: 'shot.png', mime_type: 'image/png' },
        { filename: 'spec.pdf' },
      ],
    }))).toBe('shot.png, spec.pdf')
    expect(messageLabelText(messageOf({ content: 'Attached file (read with your tools):\n- /w/err.png' }))).toBe('err.png')
  })

  it('uses the generic label for a row that records no decision', () => {
    expect(messageLabelText(makeControlResponseMessage(AgentProvider.CODEX, {}))).toBe('Responded')
  })

  it('previews an assistant content-block array', () => {
    expect(messageLabelText(messageOf({
      type: 'assistant',
      message: {
        content: [
          { type: 'text', text: 'hi' },
        ],
      },
    }))).toBe('hi')
  })

  it('returns null for a message with no labelable text', () => {
    expect(messageLabelText(messageOf({
      type: 'assistant',
      message: { content: [] },
    }))).toBeNull()
  })

  it('returns null when provider classification throws', () => {
    withThrowingPlugin(() => {
      expect(messageLabelText(agentTextMessage(4n, 'x'))).toBeNull()
    })
  })

  it('answers an explicit failed extraction when the provider extractor throws', () => {
    const plugin = registry.pluginFor(AgentProvider.CLAUDE_CODE)
    if (!plugin)
      throw new Error('the Claude test needs a registered plugin')
    const spy = vi.spyOn(registry, 'pluginFor').mockReturnValue({
      ...plugin,
      transcript: {
        ...plugin.transcript,
        classify: () => ({ kind: 'tool_result' }),
        spanRole: () => 'result',
        extractRow: () => { throw new Error('boom') },
      },
    })
    try {
      const message = messageOf({ type: 'tool_result' })
      const { extraction } = prepareChatRow(message)
      expect(extraction.kind).toBe('failed')
      if (extraction.kind === 'failed') {
        expect(extraction.payload).toEqual({ type: 'tool_result' })
        expect(extraction.error).toBeInstanceOf(Error)
      }
      expect(messageLabelText(message)).toBeNull()
    }
    finally {
      spy.mockRestore()
    }
  })
})

describe('messageLabelText over a resolved payload', () => {
  function resolvedMessage(
    agentProvider: AgentProvider,
    frame: unknown,
    provider: unknown,
    completion?: MessageCompletion,
  ): AgentChatMessage {
    return create(AgentChatMessageSchema, {
      id: 'm1',
      source: MessageSource.AGENT,
      seq: 5n,
      agentProvider,
      ...(completion !== undefined
        ? { completion }
        : {}),
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify(frame)),
      supplementalContent: new TextEncoder().encode(JSON.stringify({ [MESSAGE_SUPPLEMENT_FIELD.Provider]: provider })),
    })
  }

  it('includes the output a retained Codex command recovered', () => {
    const message = resolvedMessage(
      AgentProvider.CODEX,
      {
        threadId: 'main-thread',
        turnId: 'turn-1',
        item: {
          type: 'commandExecution',
          id: 'command-1',
          status: 'inProgress',
          command: 'printf partial',
        },
      },
      { itemId: 'command-1', itemType: 'commandExecution', aggregatedOutput: 'Running 240 tests' },
      MessageCompletion.INTERRUPTED,
    )
    expect(messageLabelText(message)).toContain('Running 240 tests')
  })

  it('includes partial Pi output that the retained supplement supplied', () => {
    const message = resolvedMessage(
      AgentProvider.PI,
      {
        type: 'tool_execution_start',
        toolCallId: 'call',
        toolName: 'bash',
        args: { command: 'ls' },
      },
      {
        toolCallId: 'call',
        toolName: 'bash',
        partialResult: {
          content: [
            { type: 'text', text: 'partial stdout' },
          ],
        },
      },
      MessageCompletion.INTERRUPTED,
    )
    expect(messageLabelText(message)).toContain('partial stdout')
  })

  it('includes the arguments a scheduled ZCode call omitted', () => {
    const message = resolvedMessage(
      AgentProvider.ZCODE,
      {
        type: 'tool.updated',
        payload: {
          kind: 'scheduled',
          toolCallId: 'call',
          toolName: 'Bash',
          inputOmitted: true,
          inputRef: 'model_stream',
        },
      },
      {
        type: 'tool.updated',
        payload: {
          kind: 'scheduled',
          toolCallId: 'call',
          input: { command: 'printf recovered' },
        },
      },
    )
    expect(messageLabelText(message)).toContain('printf recovered')
  })
})

describe('turnEndLabelText', () => {
  it('returns the reply before the turn end', () => {
    const rows = [
      agentToolMessage(10n),
      agentTextMessage(11n, 'Done.'),
      turnEndMessage(12n),
    ]
    expect(turnEndLabelText(rows, req(12n, LandmarkKind.TURN_END, 3n))).toBe('Done.')
  })

  it('skips a row at or below the floor', () => {
    const rows = [
      agentTextMessage(3n, 'Earlier turn reply'),
      turnEndMessage(4n),
    ]
    expect(turnEndLabelText(rows, req(4n, LandmarkKind.TURN_END, 3n))).toBe(messageLabelText(rows[1]!))
  })

  it('returns the divider label when no reply exists', () => {
    const rows = [
      agentToolMessage(10n),
      turnEndMessage(11n),
    ]
    expect(turnEndLabelText(rows, req(11n, LandmarkKind.TURN_END, 2n))).toBe(messageLabelText(rows[1]!))
  })
})

describe('labelRequestsFor', () => {
  it('gives each sequence its kind and the sequence of the entry before it as the floor', () => {
    const entries: TimelineEntry[] = [
      {
        seq: 2n,
        kind: LandmarkKind.USER_MESSAGE,
        completion: MessageCompletion.UNSPECIFIED,
        atMs: 1,
        role: 'prompt',
        countsAsError: false,
      },
      {
        seq: 5n,
        kind: LandmarkKind.TURN_END,
        completion: MessageCompletion.COMPLETE,
        atMs: 2,
        role: 'turn-waiting',
        countsAsError: false,
      },
      {
        seq: 9n,
        kind: LandmarkKind.SUBAGENT_REPORT,
        completion: MessageCompletion.UNSPECIFIED,
        atMs: 3,
        role: 'report',
        countsAsError: false,
      },
    ]
    expect(labelRequestsFor(entries, [2n, 99n, 9n, 5n])).toEqual([
      { seq: 2n, kind: LandmarkKind.USER_MESSAGE, floorSeq: 0n },
      { seq: 9n, kind: LandmarkKind.SUBAGENT_REPORT, floorSeq: 5n },
      { seq: 5n, kind: LandmarkKind.TURN_END, floorSeq: 2n },
    ])
  })
})

describe('warmLandmarkLabels', () => {
  it('updates a reactive reader that first saw a cold cache', () => {
    createRoot((dispose) => {
      let label: string | undefined
      createComputed(() => {
        label = cache.get('cold-agent', 5n)
      })
      expect(label).toBeUndefined()
      void cache.warm('cold-agent', [
        req(5n),
      ], sourcesOf({
        peek: () => resolvedOf(userMessage(5n, 'warmed label')),
      }))
      expect(label).toBe('warmed label')
      dispose()
    })
  })

  it('updates a reactive reader for each later label of the agent', () => {
    createRoot((dispose) => {
      let first: string | undefined
      let second: string | undefined
      createComputed(() => {
        first = cache.get('a1', 5n)
      })
      createComputed(() => {
        second = cache.get('a1', 6n)
      })
      void cache.warm('a1', [
        req(5n),
      ], sourcesOf({
        peek: () => resolvedOf(userMessage(5n, 'first label')),
      }))
      expect(first).toBe('first label')
      void cache.warm('a1', [
        req(6n),
      ], sourcesOf({
        peek: () => resolvedOf(userMessage(6n, 'second label')),
      }))
      expect(second).toBe('second label')
      dispose()
    })
  })

  it('replaces a cached label when the current message revision changes', async () => {
    const [message, setMessage] = createSignal(userMessage(5n, 'before supplement'))
    const [contentVersion, setContentVersion] = createSignal(0)
    const sources = sourcesOf({
      peek: seq => seq === 5n
        ? resolvedOf(message(), contentVersion())
        : undefined,
    })
    await cache.warm('a1', [
      req(5n),
    ], sources)
    expect(cache.get('a1', 5n, sources.peek(5n)?.revision)).toBe('before supplement')

    setMessage(userMessage(5n, 'after supplement'))
    setContentVersion(1)
    expect(cache.get('a1', 5n, sources.peek(5n)?.revision)).toBeUndefined()
    await cache.warm('a1', [
      req(5n),
    ], sources)
    expect(cache.get('a1', 5n, sources.peek(5n)?.revision)).toBe('after supplement')
  })

  it('resolves a prompt from the loaded window with no fetch', async () => {
    const fetchMessages = vi.fn()
    const msg = userMessage(5n, 'in window')
    await cache.warm('a1', [
      req(5n),
    ], sourcesOf({
      peek: seq => seq === 5n
        ? resolvedOf(msg)
        : undefined,
      fetchMessages,
    }))
    expect(fetchMessages).not.toHaveBeenCalled()
    expect(cache.get('a1', 5n)).toBe('in window')
  })

  it('fetches an out-of-window landmark and caches its extracted label', async () => {
    const fetchMessages = vi.fn().mockResolvedValue({
      messages: [
        userMessage(9n, 'far away'),
      ],
      servedLookups: 1,
    })
    const run = cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(cache.get('a1', 9n)).toBeUndefined()
    await run
    expect(cache.get('a1', 9n)).toBe('far away')
    expect(fetchMessages).toHaveBeenCalledOnce()
  })

  it('does not re-fetch a seq already resolved', async () => {
    const fetchMessages = vi.fn().mockResolvedValue({
      messages: [
        userMessage(9n, 'once'),
      ],
      servedLookups: 1,
    })
    const sources = sourcesOf({ fetchMessages })
    await cache.warm('a1', [
      req(9n),
    ], sources)
    expect(cache.get('a1', 9n)).toBe('once')
    await cache.warm('a1', [
      req(9n),
    ], sources)
    expect(fetchMessages).toHaveBeenCalledOnce()
  })

  it('sends one request for 3 prompts and 2 turn ends outside the window', async () => {
    const fetchMessages = vi.fn(async (lookups: MessageLookup[]) => ({
      messages: [
        userMessage(1n, 'p1'),
        userMessage(2n, 'p2'),
        userMessage(3n, 'p3'),
        agentTextMessage(9n, 'reply 1'),
        turnEndMessage(10n),
        agentTextMessage(19n, 'reply 2'),
        turnEndMessage(20n),
      ],
      servedLookups: lookups.length,
    }))
    await cache.warm('a1', [
      req(1n, LandmarkKind.USER_MESSAGE, 0n),
      req(2n, LandmarkKind.USER_MESSAGE, 1n),
      req(3n, LandmarkKind.USER_MESSAGE, 2n),
      req(10n, LandmarkKind.TURN_END, 3n),
      req(20n, LandmarkKind.TURN_END, 10n),
    ], sourcesOf({ fetchMessages }))

    expect(fetchMessages).toHaveBeenCalledTimes(1)
    expect(fetchMessages).toHaveBeenCalledWith([
      { seq: 1n, precedingRows: 0 },
      { seq: 2n, precedingRows: 0 },
      { seq: 3n, precedingRows: 0 },
      { seq: 10n, precedingRows: TURN_END_LABEL_PRECEDING_ROWS },
      { seq: 20n, precedingRows: TURN_END_LABEL_PRECEDING_ROWS },
    ])
    expect(cache.get('a1', 1n)).toBe('p1')
    expect(cache.get('a1', 10n)).toBe('reply 1')
    expect(cache.get('a1', 20n)).toBe('reply 2')
  })

  it('splits 60 prompt requests into two calls of 50 and 10 lookups', async () => {
    const fetchMessages = vi.fn(async (lookups: MessageLookup[]) => ({
      messages: lookups.map(l => userMessage(l.seq, `p${l.seq}`)),
      servedLookups: lookups.length,
    }))
    const requests = Array.from({ length: 60 }, (_, i) => req(BigInt(i + 1)))
    await cache.warm('a1', requests, sourcesOf({ fetchMessages }))

    expect(fetchMessages).toHaveBeenCalledTimes(2)
    expect(fetchMessages.mock.calls[0]![0]).toHaveLength(50)
    expect(fetchMessages.mock.calls[1]![0]).toHaveLength(10)
    expect(cache.get('a1', 1n)).toBe('p1')
    expect(cache.get('a1', 60n)).toBe('p60')
  })

  it('splits 20 turn-end requests into two calls of 12 and 8 lookups', async () => {
    const fetchMessages = vi.fn(async (lookups: MessageLookup[]) => ({
      messages: lookups.map(l => turnEndMessage(l.seq)),
      servedLookups: lookups.length,
    }))
    const requests = Array.from({ length: 20 }, (_, i) => req(BigInt((i + 1) * 5), LandmarkKind.TURN_END, BigInt(i * 5)))
    await cache.warm('a1', requests, sourcesOf({ fetchMessages }))

    expect(fetchMessages).toHaveBeenCalledTimes(2)
    expect(fetchMessages.mock.calls[0]![0]).toHaveLength(12)
    expect(fetchMessages.mock.calls[1]![0]).toHaveLength(8)
  })

  it('sends the lookups that a response did not serve again', async () => {
    const fetchMessages = vi.fn()
      .mockResolvedValueOnce({
        messages: [
          userMessage(1n, 'p1'),
          userMessage(2n, 'p2'),
        ],
        servedLookups: 2,
      })
      .mockResolvedValueOnce({
        messages: [
          userMessage(3n, 'p3'),
          userMessage(4n, 'p4'),
          userMessage(5n, 'p5'),
        ],
        servedLookups: 3,
      })
    await cache.warm('a1', [
      req(1n),
      req(2n),
      req(3n),
      req(4n),
      req(5n),
    ], sourcesOf({ fetchMessages }))

    expect(fetchMessages).toHaveBeenCalledTimes(2)
    expect(fetchMessages.mock.calls[1]![0].map((l: MessageLookup) => l.seq)).toEqual([3n, 4n, 5n])
    for (let i = 1n; i <= 5n; i++)
      expect(cache.get('a1', i)).toBe(`p${i}`)
  })

  it('caches empty string for the first lookup when a response serves none, and sends the rest', async () => {
    const fetchMessages = vi.fn()
      .mockResolvedValueOnce({ messages: [], servedLookups: 0 })
      .mockResolvedValueOnce({
        messages: [
          userMessage(2n, 'p2'),
          userMessage(3n, 'p3'),
        ],
        servedLookups: 2,
      })
    await cache.warm('a1', [
      req(1n),
      req(2n),
      req(3n),
    ], sourcesOf({ fetchMessages }))

    expect(fetchMessages).toHaveBeenCalledTimes(2)
    expect(fetchMessages.mock.calls[1]![0].map((l: MessageLookup) => l.seq)).toEqual([2n, 3n])
    expect(cache.get('a1', 1n)).toBe('')
    expect(cache.get('a1', 2n)).toBe('p2')
    expect(cache.get('a1', 3n)).toBe('p3')

    // No third call for seq 1n.
    await cache.warm('a1', [
      req(1n),
    ], sourcesOf({ fetchMessages }))
    expect(fetchMessages).toHaveBeenCalledTimes(2)
  })

  it('caches empty string for a served sequence that the response omits', async () => {
    const fetchMessages = vi.fn().mockResolvedValue({ messages: [], servedLookups: 1 })
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(cache.get('a1', 9n)).toBe('')
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(fetchMessages).toHaveBeenCalledTimes(1)
  })

  it('matches the loaded row revision when a fetched turn end is in a partial window', async () => {
    const turnEndBudget = turnEndMessage(10n)
    const turnEndMissing = turnEndMessage(14n)
    const turnEndUpdated = turnEndMessage(18n)
    const localBudget = resolvedOf(turnEndBudget, 0)
    const localMissing = resolvedOf(turnEndMissing, 0)
    const localUpdated = resolvedOf(turnEndUpdated, 2)
    const localRows = new Map([
      [10n, localBudget],
      [14n, localMissing],
      [18n, localUpdated],
    ])
    const fetchMessages = vi.fn()
      .mockResolvedValueOnce({ messages: [], servedLookups: 0 })
      .mockResolvedValueOnce({
        messages: [
          agentTextMessage(17n, 'reply for updated turn'),
          turnEndUpdated,
        ],
        servedLookups: 2,
      })
    const sources = sourcesOf({
      peek: seq => localRows.get(seq),
      loadedEndingAt: () => undefined,
      fetchMessages,
    })
    const requests = [
      req(10n, LandmarkKind.TURN_END, 5n),
      req(14n, LandmarkKind.TURN_END, 10n),
      req(18n, LandmarkKind.TURN_END, 14n),
    ]

    await cache.warm('a1', requests, sources)

    expect(fetchMessages).toHaveBeenCalledTimes(2)
    expect(cache.get('a1', 10n, localBudget.revision)).toBe('')
    expect(cache.get('a1', 14n, localMissing.revision)).toBe('')
    expect(cache.get('a1', 18n, localUpdated.revision)).toBe('reply for updated turn')

    // A second warm must use the cache and not fetch any of the three again.
    await cache.warm('a1', requests, sources)
    expect(fetchMessages).toHaveBeenCalledTimes(2)
  })

  it('leaves the sequences of a rejected call unresolved, and a later run fetches them again', async () => {
    const fetchMessages = vi.fn()
      .mockRejectedValueOnce(new Error('network'))
      .mockResolvedValueOnce({
        messages: [
          userMessage(9n, 'recovered'),
        ],
        servedLookups: 1,
      })
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(cache.get('a1', 9n)).toBeUndefined()

    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(cache.get('a1', 9n)).toBe('recovered')
    expect(fetchMessages).toHaveBeenCalledTimes(2)
  })

  it('releases the lookups that it never sent when the first chunk rejects', async () => {
    const fetchMessages = vi.fn()
      .mockRejectedValueOnce(new Error('boom'))
      .mockImplementation(async (lookups: MessageLookup[]) => ({
        messages: lookups.map(l => userMessage(l.seq, `p${l.seq}`)),
        servedLookups: lookups.length,
      }))
    const requests = Array.from({ length: 60 }, (_, i) => req(BigInt(i + 1)))
    await cache.warm('a1', requests, sourcesOf({ fetchMessages }))
    expect(fetchMessages).toHaveBeenCalledTimes(1)

    await cache.warm('a1', requests, sourcesOf({ fetchMessages }))
    expect(fetchMessages).toHaveBeenCalledTimes(3)
    expect(fetchMessages.mock.calls[1]![0]).toHaveLength(50)
    expect(fetchMessages.mock.calls[2]![0]).toHaveLength(10)
    expect(cache.get('a1', 60n)).toBe('p60')
  })

  it('fetches a sequence once when two runs overlap', async () => {
    let resolve!: (res: { messages: AgentChatMessage[], servedLookups: number }) => void
    const pending = new Promise<{ messages: AgentChatMessage[], servedLookups: number }>((r) => {
      resolve = r
    })
    const fetchMessages = vi.fn().mockReturnValue(pending)
    const first = cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    const second = cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    expect(fetchMessages).toHaveBeenCalledTimes(1)
    resolve({
      messages: [
        userMessage(9n, 'landed'),
      ],
      servedLookups: 1,
    })
    await Promise.all([first, second])
    expect(cache.get('a1', 9n)).toBe('landed')
  })

  it('caps the per-agent label cache at MAX_LABEL_CACHE_ENTRIES_PER_AGENT', async () => {
    const a2Msg = userMessage(1n, 'other agent')
    await cache.warm('a2', [
      req(1n),
    ], sourcesOf({
      peek: () => resolvedOf(a2Msg),
    }))
    const total = MAX_LABEL_CACHE_ENTRIES_PER_AGENT + 5
    for (let i = 1; i <= total; i++) {
      const seq = BigInt(i)
      const msg = userMessage(seq, `message ${seq}`)
      await cache.warm('a1', [
        req(seq),
      ], sourcesOf({
        peek: () => resolvedOf(msg),
      }))
    }
    expect(cache.get('a1', 1n)).toBeUndefined()
    expect(cache.get('a1', BigInt(total))).toBe(`message ${total}`)
    expect(cache.get('a2', 1n)).toBe('other agent')
  })

  it('caches empty string synchronously when loaded-window extraction throws', () => {
    withThrowingPlugin(() => {
      const fetchMessages = vi.fn()
      expect(() =>
        cache.warm('a1', [
          req(4n),
        ], sourcesOf({
          peek: seq => seq === 4n
            ? resolvedOf(agentTextMessage(4n, 'x'))
            : undefined,
          fetchMessages,
        })),
      ).not.toThrow()
      expect(cache.get('a1', 4n)).toBe('')
      expect(fetchMessages).not.toHaveBeenCalled()
    })
  })

  it('caches empty string without re-fetching when fetched-message extraction throws', async () => {
    const plugin = throwingPlugin()
    const spy = vi.spyOn(registry, 'pluginFor').mockReturnValue(plugin)
    try {
      const fetchMessages = vi.fn().mockResolvedValue({
        messages: [
          agentTextMessage(9n, 'far'),
        ],
        servedLookups: 1,
      })
      const sources = sourcesOf({ fetchMessages })
      await cache.warm('a1', [
        req(9n),
      ], sources)
      expect(cache.get('a1', 9n)).toBe('')
      await cache.warm('a1', [
        req(9n),
      ], sources)
      expect(fetchMessages).toHaveBeenCalledOnce()
    }
    finally {
      spy.mockRestore()
    }
  })

  it('ignores an invalid sequence', async () => {
    const fetchMessages = vi.fn()
    await cache.warm('a1', [
      req(0n),
      req(-1n),
    ], sourcesOf({ fetchMessages }))
    expect(fetchMessages).not.toHaveBeenCalled()
    expect(cache.get('a1', 0n)).toBeUndefined()
    expect(cache.get('a1', -1n)).toBeUndefined()
  })

  it('drops one agent\'s entries and leaves other agents intact when forgetLandmarkLabels runs', async () => {
    await cache.warm('a1', [
      req(5n),
    ], sourcesOf({
      peek: () => resolvedOf(userMessage(5n, 'agent one')),
    }))
    await cache.warm('a2', [
      req(5n),
    ], sourcesOf({
      peek: () => resolvedOf(userMessage(5n, 'agent two')),
    }))
    expect(cache.get('a1', 5n)).toBe('agent one')
    expect(cache.get('a2', 5n)).toBe('agent two')

    cache.forget('a1')
    expect(cache.get('a1', 5n)).toBeUndefined()
    expect(cache.get('a2', 5n)).toBe('agent two')
  })

  it('fences an in-flight fetch when forgetLandmarkLabels runs mid-flight', async () => {
    let resolve!: (res: { messages: AgentChatMessage[], servedLookups: number }) => void
    const pending = new Promise<{ messages: AgentChatMessage[], servedLookups: number }>((r) => {
      resolve = r
    })
    const fetchMessages = vi.fn().mockReturnValue(pending)
    const run = cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages }))
    cache.forget('a1')
    resolve({
      messages: [
        userMessage(9n, 'stale'),
      ],
      servedLookups: 1,
    })
    await run
    expect(cache.get('a1', 9n)).toBeUndefined()
  })

  it('supersedes an older in-flight fetch when re-warmed after forgetLandmarkLabels', async () => {
    let resolveOld!: (res: { messages: AgentChatMessage[], servedLookups: number }) => void
    const oldPending = new Promise<{ messages: AgentChatMessage[], servedLookups: number }>((r) => {
      resolveOld = r
    })
    const oldFetch = vi.fn().mockReturnValue(oldPending)
    const oldRun = cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages: oldFetch }))

    cache.forget('a1')
    const newFetch = vi.fn().mockResolvedValue({
      messages: [
        userMessage(9n, 'fresh'),
      ],
      servedLookups: 1,
    })
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages: newFetch }))
    expect(cache.get('a1', 9n)).toBe('fresh')

    resolveOld({
      messages: [
        userMessage(9n, 'stale'),
      ],
      servedLookups: 1,
    })
    await oldRun
    expect(cache.get('a1', 9n)).toBe('fresh')
  })

  it('re-fetches after forgetLandmarkLabels so a stale empty string does not survive', async () => {
    const gone = vi.fn().mockResolvedValue({ messages: [], servedLookups: 1 })
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages: gone }))
    expect(cache.get('a1', 9n)).toBe('')

    cache.forget('a1')
    expect(cache.get('a1', 9n)).toBeUndefined()
    const back = vi.fn().mockResolvedValue({
      messages: [
        userMessage(9n, 'now available'),
      ],
      servedLookups: 1,
    })
    await cache.warm('a1', [
      req(9n),
    ], sourcesOf({ fetchMessages: back }))
    expect(cache.get('a1', 9n)).toBe('now available')
    expect(back).toHaveBeenCalledOnce()
  })
})

describe('warmLandmarkLabels of a label that reads a settings label', () => {
  function devinPlanApproval(): AgentChatMessage {
    const message = makeControlResponseMessage(AgentProvider.DEVIN, { approved: true }, undefined, {
      prompt: create(ControlPromptSchema, {
        kind: { case: 'plan', value: {} },
      }),
      decision: create(ControlDecisionSchema, {
        kind: {
          case: 'plan',
          value: { approve: true, permissionMode: 'accept-edits' },
        },
      }),
    })
    message.seq = 5n
    return message
  }

  function devinModeLabels(): void {
    updateSettingsLabelCache(AgentProvider.DEVIN, [
      create(AvailableOptionGroupSchema, {
        id: 'permissionMode',
        options: [
          { id: 'accept-edits', name: 'Accept Edits' },
        ],
      }),
    ])
  }

  it('resolves the row again when the settings label that it read arrives', async () => {
    const approval = devinPlanApproval()
    const sources = sourcesOf({
      peek: seq => seq === 5n
        ? resolvedOf(approval)
        : undefined,
    })
    await cache.warm('a1', [
      req(5n, LandmarkKind.CONTROL_RESPONSE),
    ], sources)
    expect(cache.get('a1', 5n)).toBe('Approve (accept-edits)')

    devinModeLabels()
    // The cached label shows the mode by its raw value: it returns undefined until a warm.
    expect(cache.get('a1', 5n)).toBeUndefined()
    await cache.warm('a1', [
      req(5n, LandmarkKind.CONTROL_RESPONSE),
    ], sources)
    expect(cache.get('a1', 5n)).toBe('Approve (Accept Edits)')
  })

  it('keeps the cached label while the settings labels that it read are unchanged', async () => {
    const approval = devinPlanApproval()
    await cache.warm('a1', [
      req(5n, LandmarkKind.CONTROL_RESPONSE),
    ], sourcesOf({
      peek: seq => seq === 5n
        ? resolvedOf(approval)
        : undefined,
    }))
    updateSettingsLabelCache(AgentProvider.DEVIN, [
      create(AvailableOptionGroupSchema, {
        id: 'model',
        options: [
          { id: 'devin-model', name: 'Devin Model' },
        ],
      }),
    ])
    expect(cache.get('a1', 5n)).toBe('Approve (accept-edits)')
  })

  it('re-resolves in a computation when a settings label that it read arrives', () => {
    const approval = devinPlanApproval()
    const sources = sourcesOf({
      peek: seq => seq === 5n
        ? resolvedOf(approval)
        : undefined,
    })

    let label: string | undefined
    createRoot((dispose) => {
      createComputed(() => {
        void cache.warm('a1', [
          req(5n, LandmarkKind.CONTROL_RESPONSE),
        ], sources)
      })
      createComputed(() => {
        label = cache.get('a1', 5n)
      })
      expect(label).toBe('Approve (accept-edits)')

      devinModeLabels()
      expect(label).toBe('Approve (Accept Edits)')
      dispose()
    })
  })

  it('fetches an out-of-window label again when the settings label that it read arrives', async () => {
    const fetchMessages = vi.fn(async () => ({
      messages: [
        devinPlanApproval(),
      ],
      servedLookups: 1,
    }))
    const sources = sourcesOf({ fetchMessages })
    await cache.warm('a1', [
      req(5n, LandmarkKind.CONTROL_RESPONSE),
    ], sources)
    expect(cache.get('a1', 5n)).toBe('Approve (accept-edits)')

    devinModeLabels()
    expect(cache.get('a1', 5n)).toBeUndefined()
    await cache.warm('a1', [
      req(5n, LandmarkKind.CONTROL_RESPONSE),
    ], sources)
    expect(cache.get('a1', 5n)).toBe('Approve (Accept Edits)')
    expect(fetchMessages).toHaveBeenCalledTimes(2)
  })

  it('warms an out-of-window label again in a computation when the settings label arrives', async () => {
    const fetchMessages = vi.fn(async () => ({
      messages: [
        devinPlanApproval(),
      ],
      servedLookups: 1,
    }))
    const sources = sourcesOf({ fetchMessages })
    let label: string | undefined
    const dispose = createRoot((dispose) => {
      createComputed(() => {
        void cache.warm('a1', [
          req(5n, LandmarkKind.CONTROL_RESPONSE),
        ], sources)
      })
      createComputed(() => {
        label = cache.get('a1', 5n)
      })
      return dispose
    })
    try {
      await vi.waitFor(() => expect(label).toBe('Approve (accept-edits)'))
      devinModeLabels()
      await vi.waitFor(() => expect(label).toBe('Approve (Accept Edits)'))
    }
    finally {
      dispose()
    }
  })

  it('extracts preview text from agent error, subagent report, and compaction notification rows', () => {
    const errorRow = create(AgentChatMessageSchema, {
      id: 'notif-err',
      seq: 2n,
      source: MessageSource.LEAPMUX,
      agentProvider: AgentProvider.CLAUDE_CODE,
      landmarkKind: LandmarkKind.AGENT_ERROR,
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'agent_error',
        error: 'Rate limit exceeded',
      })),
    })
    expect(messageLabelText(errorRow)).toBe('Rate limit exceeded')

    const reportRow = create(AgentChatMessageSchema, {
      id: 'notif-report',
      seq: 3n,
      source: MessageSource.LEAPMUX,
      agentProvider: AgentProvider.CLAUDE_CODE,
      landmarkKind: LandmarkKind.SUBAGENT_REPORT,
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'subagent_report',
        label: 'Researcher',
        text: 'Found 3 callers',
      })),
    })
    expect(messageLabelText(reportRow)).toBe('Researcher: Found 3 callers')

    const compactionRow = create(AgentChatMessageSchema, {
      id: 'notif-compact',
      seq: 4n,
      source: MessageSource.LEAPMUX,
      agentProvider: AgentProvider.CLAUDE_CODE,
      landmarkKind: LandmarkKind.COMPACTION,
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'compaction_ended',
      })),
    })
    expect(messageLabelText(compactionRow)).toBe('Context compacted')

    const commandNotifRow = (renderInfo: Record<string, unknown>) => create(AgentChatMessageSchema, {
      id: 'notif-command',
      seq: 5n,
      source: MessageSource.AGENT,
      agentProvider: AgentProvider.ANTIGRAVITY_CLI,
      landmarkKind: LandmarkKind.SUBAGENT_REPORT,
      contentCompression: ContentCompression.NONE,
      supplementalContentCompression: ContentCompression.NONE,
      content: new TextEncoder().encode(JSON.stringify({
        type: 'CORTEX_STEP_TYPE_SYSTEM_MESSAGE',
        systemMessage: {
          eventType: 'task_notification',
          renderInfo,
        },
      })),
    })
    expect(messageLabelText(commandNotifRow({
      title: 'Run Vitest finished',
      contentBlocks: [
        {
          terminal: { command: 'bunx vitest', output: 'ok\n', exitCode: 0 },
        },
      ],
    }))).toBe('Run Vitest finished')
    expect(messageLabelText(commandNotifRow({
      contentBlocks: [
        {
          terminal: { command: 'bunx vitest', output: 'ok\n', exitCode: 0 },
        },
      ],
    }))).toBe('bunx vitest')
    expect(messageLabelText(commandNotifRow({
      contentBlocks: [
        {
          terminal: { output: 'all green\n', exitCode: 0 },
        },
      ],
    }))).toBe('all green')
  })

  it('fences an in-flight RPC when a local window row arrives before the RPC settles', async () => {
    let resolveFetch!: (val: { messages: AgentChatMessage[], servedLookups: number }) => void
    const fetchMessages = vi.fn(() => new Promise<{ messages: AgentChatMessage[], servedLookups: number }>((resolve) => {
      resolveFetch = resolve
    }))
    let localMsg: AgentChatMessage | undefined
    const sources: LabelSources = {
      peek: seq => (seq === 5n && localMsg !== undefined
        ? {
            message: localMsg,
            original: {} as never,
            resolved: {} as never,
            revision: {
              id: localMsg.id,
              seq: 5n,
              contentVersion: 2,
              supplementalRevision: 0n,
            },
          }
        : undefined),
      loadedEndingAt: () => undefined,
      fetchMessages,
    }

    const first = cache.warm('a1', [
      req(5n, LandmarkKind.USER_MESSAGE),
    ], sources)
    // Newer local row enters window while RPC is still in flight.
    localMsg = userMessage(5n, 'Fresh local text')
    await cache.warm('a1', [
      req(5n, LandmarkKind.USER_MESSAGE),
    ], sources)
    expect(cache.get('a1', 5n, sources.peek(5n)!.revision)).toBe('Fresh local text')

    // Stale RPC finally settles with older text; must NOT overwrite the fresher local cache entry.
    resolveFetch({
      messages: [
        userMessage(5n, 'Stale RPC text'),
      ],
      servedLookups: 1,
    })
    await first
    expect(cache.get('a1', 5n, sources.peek(5n)!.revision)).toBe('Fresh local text')
  })

  it('notifies mounted subscribers when forgetLandmarkLabels clears an agent', () => {
    const sources = sourcesOf({
      peek: seq => (seq === 1n
        ? resolvedOf(userMessage(1n, 'Hello'))
        : undefined),
    })
    let observed: string | undefined
    const dispose = createRoot((dispose) => {
      createComputed(() => {
        observed = cache.get('a1', 1n)
      })
      return dispose
    })
    try {
      void cache.warm('a1', [
        req(1n, LandmarkKind.USER_MESSAGE),
      ], sources)
      expect(observed).toBe('Hello')
      cache.forget('a1')
      expect(observed).toBeUndefined()
    }
    finally {
      dispose()
    }
  })

  it('isolates independent createLandmarkLabelCache instances', async () => {
    const first = createLandmarkLabelCache()
    const second = createLandmarkLabelCache()
    const sources = sourcesOf({
      peek: seq => (seq === 1n
        ? resolvedOf(userMessage(1n, 'Scoped'))
        : undefined),
    })
    await first.warm('a1', [
      req(1n, LandmarkKind.USER_MESSAGE),
    ], sources)
    expect(first.get('a1', 1n)).toBe('Scoped')
    expect(second.get('a1', 1n)).toBeUndefined()
  })
})
