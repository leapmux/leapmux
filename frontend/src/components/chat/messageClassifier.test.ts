import type { MessageCategory } from '~/components/chat/messageClassifier'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { classifyMessage, toClassificationInput } from '~/components/chat/messageClassifier'
import { bubbleRunsToRightEdge, isMirroredMessageRow, messageBubbleClass, messageRowChrome, messageRowChromeClass, messageRowClass, rowIsWidened } from '~/components/chat/messageRowLayout'
import * as chatStyles from '~/components/chat/messageStyles.css'
import { resolveMessageForRendering } from '~/components/chat/providers/registry'
import { input } from '~/components/chat/providers/testUtils'
import { ALL_PROVIDERS } from '~/generated/contracts/providers'
import { TURN_END_WITHOUT_FRAME_TYPE } from '~/generated/contracts/worker-vocab'
import { AgentChatMessageSchema, AgentProvider, AssembledMessageKind, ContentCompression, LandmarkKind, MessageSource } from '~/generated/proto/leapmux/v1/agent_pb'
import { parseMessageContent } from '~/lib/messageParser'
import { makeControlResponseMessage } from '~/test-support/messageFactory'

it('classifies an assembled plan from typed row metadata', () => {
  expect(classifyMessage({
    ...input({ type: 'assembled_message', text: 'plan' }),
    assembledKind: AssembledMessageKind.PLAN,
  })).toEqual({ kind: 'assistant_plan' })
})

describe('turn-end rows without a native frame', () => {
  function classifyProto(
    content: Record<string, unknown>,
    landmarkKind: LandmarkKind,
    agentProvider = AgentProvider.CLAUDE_CODE,
  ) {
    const msg = create(AgentChatMessageSchema, {
      id: 'm1',
      agentProvider,
      source: MessageSource.AGENT,
      content: new TextEncoder().encode(JSON.stringify(content)),
      contentCompression: ContentCompression.NONE,
      landmarkKind,
    })
    const resolved = resolveMessageForRendering(parseMessageContent(msg), msg.agentProvider)
    return classifyMessage(toClassificationInput(resolved, msg))
  }

  it('classifies the neutral turn_end_without_frame envelope as a result_divider before provider plugins', () => {
    expect(classifyProto({ type: TURN_END_WITHOUT_FRAME_TYPE }, LandmarkKind.TURN_END)).toEqual({
      kind: 'result_divider',
      withoutFrame: true,
    })
    expect(classifyProto({ type: TURN_END_WITHOUT_FRAME_TYPE }, LandmarkKind.TURN_END, AgentProvider.UNSPECIFIED)).toEqual({
      kind: 'result_divider',
      withoutFrame: true,
    })
  })

  it('leaves unrecognized payloads as unknown even when marked LandmarkKind.TURN_END', () => {
    expect(classifyProto({}, LandmarkKind.UNSPECIFIED)).toEqual({ kind: 'unknown' })
    expect(classifyProto({}, LandmarkKind.TURN_END)).toEqual({ kind: 'unknown' })
  })

  it('keeps the plugin category for a native result frame with LandmarkKind.TURN_END', () => {
    expect(classifyProto({ type: 'result', subtype: 'success' }, LandmarkKind.TURN_END))
      .toEqual({ kind: 'result_divider' })
  })
})

/**
 * Every kind the classifier can produce. The `satisfies Record<...>` annotation is
 * the guard: a new member of `MessageCategory` fails `tsc` here until it is listed,
 * which is what forces the whole-domain sweeps below to stay whole.
 */
const ALL_MESSAGE_KINDS = Object.keys({
  artifact_publication: true,
  assistant_text: true,
  assistant_thinking: true,
  assistant_plan: true,
  control_response: true,
  hidden: true,
  notification: true,
  plan_execution: true,
  result_divider: true,
  tool_result: true,
  tool_use: true,
  unknown: true,
  unsupported_provider: true,
  user_content: true,
  user_text: true,
} satisfies Record<MessageCategory['kind'], true>) as MessageCategory['kind'][]

/** Every source a persisted row can carry. */
const ALL_MESSAGE_SOURCES = [
  MessageSource.UNSPECIFIED,
  MessageSource.USER,
  MessageSource.AGENT,
  MessageSource.LEAPMUX,
] as const

// ---------------------------------------------------------------------------
// Helper to build assistant message payloads
// ---------------------------------------------------------------------------

function assistantMsg(content: unknown[]) {
  return {
    type: 'assistant',
    message: { content },
  }
}

function userMsg(content: unknown) {
  return {
    type: 'user',
    message: { content },
  }
}

function wrapper(firstMessage: Record<string, unknown>) {
  return {
    old_seqs: [],
    messages: [firstMessage],
  }
}

// ---------------------------------------------------------------------------
// classifyMessage
// ---------------------------------------------------------------------------

describe('classifyMessage', () => {
  // -- notification (consolidated thread) -----------------------------------

  describe('notification (consolidated thread)', () => {
    it('classifies wrapper with settings_changed first message', () => {
      const result = classifyMessage(input(undefined, wrapper({
        type: 'settings_changed',
        changes: {
          model: { old: 'a', new: 'b' },
        },
      })))
      expect(result.kind).toBe('notification')
    })

    it('classifies wrapper with context_cleared first message', () => {
      const result = classifyMessage(input(undefined, wrapper({ type: 'context_cleared' })))
      expect(result.kind).toBe('notification')
    })

    it('classifies wrapper when a notification appears after a hidden lifecycle message', () => {
      const result = classifyMessage(input(undefined, {
        old_seqs: [],
        messages: [
          { type: 'system', subtype: 'init' },
          { type: 'context_cleared' },
        ],
      }))
      expect(result.kind).toBe('notification')
    })

    it('classifies wrapper with interrupted first message', () => {
      const result = classifyMessage(input(undefined, wrapper({ type: 'interrupted' })))
      expect(result.kind).toBe('notification')
    })

    it('classifies wrapper with non-allowed rate_limit as a notification', () => {
      const result = classifyMessage(input(undefined, wrapper({
        type: 'rate_limit_event',
        rate_limit_info: { status: 'rate_limited' },
      })))
      expect(result.kind).toBe('notification')
    })

    it('classifies wrapper with only allowed rate_limit as hidden', () => {
      const result = classifyMessage(input(undefined, wrapper({
        type: 'rate_limit_event',
        rate_limit_info: { status: 'allowed' },
      })))
      expect(result.kind).toBe('hidden')
    })

    it('filters allowed rate_limit from mixed notification thread', () => {
      const msgs = [
        { type: 'context_cleared' },
        {
          type: 'rate_limit_event',
          rate_limit_info: { status: 'allowed' },
        },
      ]
      const result = classifyMessage(input(undefined, { old_seqs: [], messages: msgs }))
      expect(result.kind).toBe('notification')
      if (result.kind === 'notification') {
        expect(result.entries).toStrictEqual([
          { kind: 'context-cleared' },
        ])
      }
    })

    it('classifies wrapper with system (non-init, non-task_notification) first message', () => {
      const result = classifyMessage(input(undefined, wrapper({ type: 'system', subtype: 'compact_boundary' })))
      expect(result.kind).toBe('notification')
    })

    it('does not classify wrapper with system init as a notification', () => {
      const parent = { type: 'system', subtype: 'init' }
      const result = classifyMessage(input(parent, wrapper(parent)))
      expect(result.kind).not.toBe('notification')
    })

    it('does not classify wrapper with system task_notification as a notification', () => {
      const parent = { type: 'system', subtype: 'task_notification' }
      const result = classifyMessage(input(parent, wrapper(parent)))
      expect(result.kind).not.toBe('notification')
    })

    it('does not classify null wrapper as a notification', () => {
      const result = classifyMessage(input({ type: 'assistant' }))
      expect(result.kind).not.toBe('notification')
    })

    it('classifies empty messages array as hidden (consolidated no-op)', () => {
      const result = classifyMessage(input(undefined, { old_seqs: [], messages: [] }))
      // Empty wrapper (all notifications consolidated to no-ops) is hidden
      expect(result.kind).toBe('hidden')
    })

    it('returns parsed entries in the notification category', () => {
      const msgs = [
        { type: 'context_cleared' },
        { type: 'interrupted' },
      ]
      const result = classifyMessage(input(undefined, { old_seqs: [], messages: msgs }))
      expect(result.kind).toBe('notification')
      if (result.kind === 'notification') {
        expect(result.entries).toStrictEqual([
          { kind: 'context-cleared' },
          { kind: 'text', text: 'Interrupted' },
        ])
      }
    })
  })

  // -- unknown (null parent) ------------------------------------------------

  it('returns unknown when parentObject is undefined and wrapper is null', () => {
    expect(classifyMessage(input()).kind).toBe('unknown')
  })

  // -- unsupported provider (no registered plugin) --------------------------

  it('classifies an UNSPECIFIED provider as unsupported_provider (no Claude guess)', () => {
    // The provider is the proto-0 default; there is no plugin, so refuse to guess
    // Claude and surface the message as unsupported rather than mis-rendering it.
    const result = classifyMessage(input({ type: 'result', duration_ms: 5 }, null, AgentProvider.UNSPECIFIED))
    expect(result.kind).toBe('unsupported_provider')
  })

  it('classifies an unregistered provider value as unsupported_provider', () => {
    // A provider enum the frontend has no plugin for (e.g. backend/frontend
    // version skew) must surface loudly, not fall back to Claude's renderers.
    const result = classifyMessage(input({ type: 'assistant' }, null, 999 as AgentProvider))
    expect(result.kind).toBe('unsupported_provider')
  })

  // -- LeapMux's own user row, whatever the provider ------------------------

  describe('LeapMux user rows across provider hydration', () => {
    // A tab projected from the CRDT has no provider until metadata hydration ends.
    it('classifies LeapMux\'s flat user payload as user_content', () => {
      const result = classifyMessage(input({ content: 'hi' }, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      expect(result.kind).toBe('user_content')
    })

    it('keeps that row out of META_KINDS, so it stays widened and mirrored', () => {
      // The geometry half: a META kind is neither mirrored nor widened, which is
      // what made the pending bubble 32px narrower than its own echo.
      const { kind } = classifyMessage(input({ content: 'hi' }, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      expect(isMirroredMessageRow(kind, MessageSource.USER)).toBe(true)
      expect(rowIsWidened(kind, MessageSource.USER)).toBe(true)
      expect(bubbleRunsToRightEdge(kind, MessageSource.USER)).toBe(true)
    })

    it('carries attachments through, since they are part of the same payload', () => {
      const result = classifyMessage(input(
        {
          content: 'see this',
          attachments: [
            { filename: 'a.png' },
          ],
        },
        null,
        AgentProvider.UNSPECIFIED,
        MessageSource.USER,
      ))
      expect(result.kind).toBe('user_content')
    })

    it('still reports a TAGGED user envelope as unsupported_provider', () => {
      // A `type` key marks a provider's own wire shape, which LeapMux's flat user
      // payload never carries -- and which the neutral renderer cannot draw.
      const result = classifyMessage(input({ type: 'user', content: 'hi' }, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      expect(result.kind).toBe('unsupported_provider')
    })

    it('still reports a user row with no content string as unsupported_provider', () => {
      const result = classifyMessage(input({ attachments: [] }, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      expect(result.kind).toBe('unsupported_provider')
    })

    it('still reports a row with no parsed object as unsupported_provider', () => {
      // An envelope that failed to parse leaves parentObject undefined. There is
      // nothing to read, so the loud error is the right answer even for a user row.
      const result = classifyMessage(input(undefined, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      expect(result.kind).toBe('unsupported_provider')
    })

    it('takes an attachment-only send, whose content is the empty string', () => {
      // Sending a file with no typed text persists `content: ''`. The empty string
      // is still a string, so this is a real user row -- and the one whose payload
      // most looks like an absent field.
      const result = classifyMessage(input(
        {
          content: '',
          attachments: [
            { filename: 'diagram.png' },
          ],
        },
        null,
        AgentProvider.UNSPECIFIED,
        MessageSource.USER,
      ))
      expect(result.kind).toBe('user_content')
    })

    it.each([
      ['UNSPECIFIED', MessageSource.UNSPECIFIED],
      ['LEAPMUX', MessageSource.LEAPMUX],
      ['AGENT', MessageSource.AGENT],
    ])('reports the same payload from a %s source as unsupported_provider', (_label, source) => {
      // The carve-out is for rows LeapMux WROTE, so it turns on the SOURCE and not
      // on the shape: agent bytes that happen to hold a `content` string are still
      // a provider envelope nobody can read. Swept rather than asserted once,
      // because widening the predicate to "any row that looks flat" is the mistake
      // that would put those bytes in a user card.
      const result = classifyMessage(input({ content: 'hi' }, null, AgentProvider.UNSPECIFIED, source))
      expect(result.kind).toBe('unsupported_provider')
    })

    it('leaves a notification thread to the notification path', () => {
      // A wrapper classifies as a notification wherever it comes from; the
      // carve-out must not intercept one that happens to be user-sourced.
      const result = classifyMessage(input(
        { content: 'hi' },
        wrapper({ type: 'settings_changed' }),
        AgentProvider.UNSPECIFIED,
        MessageSource.USER,
      ))
      expect(result.kind).not.toBe('user_content')
    })

    it('agrees with the plugin that would have read the same payload', () => {
      // Provider hydration must not change the classification of a user row.
      // Claude reaches user_content through its own plugin; assert the
      // two answers are equal rather than restating the literal, so a plugin that
      // moves this payload elsewhere fails here instead of drifting silently.
      const payload = { content: 'hi' }
      const withoutPlugin = classifyMessage(input(payload, null, AgentProvider.UNSPECIFIED, MessageSource.USER))
      const withPlugin = classifyMessage(input(payload, null, AgentProvider.CLAUDE_CODE, MessageSource.USER))
      expect(withoutPlugin.kind).toBe(withPlugin.kind)
    })

    it('keeps a CodeBuddy attachment row visible after provider hydration', () => {
      const result = classifyMessage(input(
        {
          content: 'Inspect this file.',
          attachments: [
            { filename: 'codebuddy-blob.bin' },
          ],
        },
        null,
        AgentProvider.CODEBUDDY,
        MessageSource.USER,
      ))
      expect(result.kind).toBe('user_content')
    })

    it('classifies a stored envelope with a hidden flag as user content', () => {
      const hidden = classifyMessage(input({ content: 'hidden', hidden: true }, null, AgentProvider.CODEBUDDY, MessageSource.USER))
      const plan = classifyMessage(input({ content: 'run plan', planExecution: true }, null, AgentProvider.CODEBUDDY, MessageSource.USER))
      expect(hidden.kind).toBe('user_content')
      expect(plan.kind).toBe('plan_execution')
    })
  })

  // -- hidden ---------------------------------------------------------------

  describe('hidden', () => {
    it('classifies system init as hidden', () => {
      const result = classifyMessage(input({ type: 'system', subtype: 'init' }))
      expect(result.kind).toBe('hidden')
    })

    it('classifies a non-final system status as unknown', () => {
      // The worker stores no status frame except the failed end (B7), so the
      // classifier hides none: an old row draws the no-display card.
      const result = classifyMessage(input({ type: 'system', subtype: 'status', status: 'running' }))
      expect(result.kind).toBe('unknown')
    })

    it('classifies a stored compacting status as unknown', () => {
      const result = classifyMessage(input({ type: 'system', subtype: 'status', status: 'compacting' }))
      expect(result.kind).toBe('unknown')
    })
  })

  // -- task_notification ----------------------------------------------------

  it('classifies system task_notification as hidden', () => {
    const result = classifyMessage(input({ type: 'system', subtype: 'task_notification' }))
    expect(result.kind).toBe('hidden')
  })

  // -- notification (system fallback) ---------------------------------------

  describe('notification', () => {
    it('classifies system compact_boundary as notification', () => {
      const result = classifyMessage(input({ type: 'system', subtype: 'compact_boundary' }))
      expect(result.kind).toBe('notification')
    })

    it('classifies system microcompact_boundary as notification', () => {
      const result = classifyMessage(input({ type: 'system', subtype: 'microcompact_boundary' }))
      expect(result.kind).toBe('notification')
    })

    it('keeps a system subtype with no notification entry for the last-resort card', () => {
      const result = classifyMessage(input({ type: 'system', subtype: 'something_else' }))
      expect(result).toEqual({ kind: 'notification', entries: [] })
    })

    it('does not produce a stored compaction start notification', () => {
      // No worker writes a stored compaction start (decision 21); a status
      // frame an older build stored draws the no-display card.
      const result = classifyMessage(input({ type: 'system', subtype: 'status', status: 'compacting' }))
      expect(result.kind).toBe('unknown')
    })

    it('classifies interrupted as notification', () => {
      const result = classifyMessage(input({ type: 'interrupted' }))
      expect(result.kind).toBe('notification')
    })

    it('classifies context_cleared as notification', () => {
      const result = classifyMessage(input({ type: 'context_cleared' }))
      expect(result.kind).toBe('notification')
    })

    it('classifies settings_changed as notification', () => {
      const result = classifyMessage(input({
        type: 'settings_changed',
        changes: {
          model: { old: 'a', new: 'b' },
        },
      }))
      expect(result.kind).toBe('notification')
    })

    it('classifies non-allowed rate_limit as notification', () => {
      const result = classifyMessage(input({
        type: 'rate_limit_event',
        rate_limit_info: { rateLimitType: 'five_hour', status: 'rate_limited' },
      }))
      expect(result.kind).toBe('notification')
    })

    it('classifies allowed rate_limit as hidden', () => {
      const result = classifyMessage(input({
        type: 'rate_limit_event',
        rate_limit_info: { status: 'allowed' },
      }))
      expect(result.kind).toBe('hidden')
    })
  })

  // -- result_divider -------------------------------------------------------

  it('classifies result as result_divider', () => {
    const result = classifyMessage(input({ type: 'result' }))
    expect(result.kind).toBe('result_divider')
  })

  it('leaves an obsolete compact summary flag unknown', () => {
    const result = classifyMessage(input({ isCompactSummary: true }))
    expect(result.kind).toBe('unknown')
  })

  it('leaves an unset compact summary flag unknown', () => {
    const result = classifyMessage(input({ isCompactSummary: false }))
    expect(result.kind).toBe('unknown')
  })

  // -- control_response -----------------------------------------------------

  it('classifies separate control-response metadata for every provider', () => {
    for (const provider of ALL_PROVIDERS) {
      const message = makeControlResponseMessage(provider, {
        result: { decision: 'accept' },
      })
      const parsed = parseMessageContent(message)
      expect(classifyMessage({
        ...resolveMessageForRendering(parsed, provider),
        agentProvider: provider,
      }).kind).toBe('control_response')
    }
  })

  it('does NOT short-circuit a control-response-shaped row that sits inside a notification thread', () => {
    // The row is persisted standalone, never inside a thread, so the shared classifier guards on
    // !wrapper to preserve each plugin's wrapper-first precedence: a thread whose first message
    // happens to look synthetic still classifies as its plugin's kind, not control_response.
    const row = {
      isSynthetic: true,
      controlResponse: { provider: 'X', response: {} },
    }
    const wrapped = input(row, {
      old_seqs: [],
      messages: [row],
    }, AgentProvider.CLAUDE_CODE)
    expect(classifyMessage(wrapped).kind).not.toBe('control_response')
  })

  it('does not classify non-synthetic with controlResponse', () => {
    const result = classifyMessage(input({
      controlResponse: { provider: 'CLAUDE_CODE', response: {} },
    }))
    expect(result.kind).not.toBe('control_response')
  })

  it('does not classify synthetic without controlResponse object', () => {
    const result = classifyMessage(input({ isSynthetic: true, controlResponse: 'string' }))
    expect(result.kind).not.toBe('control_response')
  })

  // -- assistant messages ---------------------------------------------------

  describe('assistant messages', () => {
    // The classification states the KIND and nothing else: the tool block itself
    // is the provider's own bytes, which the extractor reads from the payload.
    it('classifies tool_use', () => {
      const toolUseBlock = {
        type: 'tool_use',
        name: 'Bash',
        input: { command: 'ls' },
      }
      expect(classifyMessage(input(assistantMsg([toolUseBlock])))).toEqual({ kind: 'tool_use' })
    })

    it('tool_use takes priority over text', () => {
      const toolUseBlock = { type: 'tool_use', name: 'Read', input: {} }
      const textBlock = { type: 'text', text: 'hello' }
      const result = classifyMessage(input(assistantMsg([textBlock, toolUseBlock])))
      expect(result.kind).toBe('tool_use')
    })

    it('tool_use takes priority over thinking', () => {
      const toolUseBlock = { type: 'tool_use', name: 'Read', input: {} }
      const thinkingBlock = { type: 'thinking', thinking: 'some reasoning' }
      const result = classifyMessage(input(assistantMsg([thinkingBlock, toolUseBlock])))
      expect(result.kind).toBe('tool_use')
    })

    it('classifies assistant_text', () => {
      const result = classifyMessage(input(assistantMsg([
        { type: 'text', text: 'hello' },
      ])))
      expect(result.kind).toBe('assistant_text')
    })

    it('text takes priority over thinking', () => {
      const textBlock = { type: 'text', text: 'hello' }
      const thinkingBlock = { type: 'thinking', thinking: 'some reasoning' }
      const result = classifyMessage(input(assistantMsg([thinkingBlock, textBlock])))
      expect(result.kind).toBe('assistant_text')
    })

    it('classifies assistant_thinking', () => {
      const result = classifyMessage(input(
        assistantMsg([
          { type: 'thinking', thinking: 'reasoning here', signature: 'sig' },
        ]),
      ))
      expect(result.kind).toBe('assistant_thinking')
    })

    it('returns unknown for assistant with no message field', () => {
      const result = classifyMessage(input({ type: 'assistant' }))
      expect(result.kind).toBe('unknown')
    })

    it('returns unknown for assistant with empty content array', () => {
      const result = classifyMessage(input(assistantMsg([])))
      expect(result.kind).toBe('unknown')
    })

    it('returns unknown for assistant with non-array content', () => {
      const result = classifyMessage(input({
        type: 'assistant',
        message: { content: 'string' },
      }))
      expect(result.kind).toBe('unknown')
    })

    it('returns unknown for assistant with non-object message', () => {
      const result = classifyMessage(input({ type: 'assistant', message: 'not an object' }))
      expect(result.kind).toBe('unknown')
    })

    it('classifies a tool_use block that states no name', () => {
      expect(classifyMessage(input(assistantMsg([
        { type: 'tool_use' },
      ])))).toEqual({ kind: 'tool_use' })
    })
  })

  // -- user messages --------------------------------------------------------

  describe('user messages', () => {
    it('leaves a stored native user string unknown', () => {
      const result = classifyMessage(input(userMsg('hello world')))
      expect(result.kind).toBe('unknown')
    })

    it('classifies tool_result', () => {
      const result = classifyMessage(input(
        userMsg([
          { type: 'tool_result', content: 'result' },
        ]),
      ))
      expect(result.kind).toBe('tool_result')
    })

    it('returns unknown for user with no message field', () => {
      const result = classifyMessage(input({ type: 'user' }))
      expect(result.kind).toBe('unknown')
    })

    it('returns unknown for user with non-object message', () => {
      const result = classifyMessage(input({ type: 'user', message: 'string' }))
      expect(result.kind).toBe('unknown')
    })

    it('returns unknown for user with array content but no tool_result', () => {
      const result = classifyMessage(input(userMsg([
        { type: 'text', text: 'hi' },
      ])))
      expect(result.kind).toBe('unknown')
    })
  })

  // -- user_content ---------------------------------------------------------

  it('classifies plain object with string content and no type as user_content', () => {
    const result = classifyMessage(input({ content: 'hello' }))
    expect(result.kind).toBe('user_content')
  })

  it('does not classify object with type and content as user_content', () => {
    const result = classifyMessage(input({ type: 'something', content: 'hello' }))
    expect(result.kind).not.toBe('user_content')
  })

  // -- unknown (fallback) ---------------------------------------------------

  it('returns unknown for unrecognized type', () => {
    const result = classifyMessage(input({ type: 'something_unknown' }))
    expect(result.kind).toBe('unknown')
  })

  it('returns unknown for empty object', () => {
    const result = classifyMessage(input({}))
    expect(result.kind).toBe('unknown')
  })

  // -- worker-written notifications ----------------------------------------

  // Worker notices use the same dispatch before every provider plugin.
  describe('worker-written notification', () => {
    const statusNotice = { type: 'agent_status', text: 'The child supplied its final report.' }
    const report = { type: 'subagent_report', label: 'Reviewer', text: 'Report' }

    it.each(ALL_PROVIDERS)('classifies a Worker status notice as a notification for provider %s', (provider) => {
      const result = classifyMessage(input(statusNotice, null, provider))
      expect(result.kind).toBe('notification')
      expect(result.kind === 'notification' && result.entries).toHaveLength(1)
    })

    it.each(ALL_PROVIDERS)('classifies subagent_report as a notification for provider %s', (provider) => {
      const result = classifyMessage(input(report, null, provider))
      expect(result.kind).toBe('notification')
      expect(result.kind === 'notification' && result.entries).toEqual([
        { kind: 'subagent-report', label: 'Reviewer', text: 'Report' },
      ])
    })

    it('carries every final status through unchanged', () => {
      for (const status of [
        'completed',
        'failed',
        'stopped',
        'interrupted',
      ]) {
        const parent = { type: 'subagent_report', text: 'Native child report', status }
        const result = classifyMessage(input(parent))
        expect(result.kind === 'notification' && result.entries).toEqual([
          { kind: 'subagent-report', text: 'Native child report', status },
        ])
      }
    })

    // The branch is scoped to the types the the worker writes, never to the whole
    // NOTIFICATION_TYPE vocabulary: Codex suppresses its own `agent_error` for a
    // turn it already reported, and a blanket membership test placed ahead of
    // plugin?.transcript.classify would render that hidden row again.
    it('leaves an agent-emitted type to the provider plugin', () => {
      // B47 removed Codex's orphan reply rule; an agent_error reaches the
      // plugin, which reads it as a notification.
      const result = classifyMessage(
        input({ type: 'agent_error', error: 'Codex turn failed' }, null, AgentProvider.CODEX),
      )
      expect(result.kind).toBe('notification')
    })

    // Every notification the worker PERSISTS arrives wrapped: `wrapNotifContent`
    // puts it in a `notification_thread` envelope, so `parseMessageContent` sets
    // `wrapper` and the carve-out above -- which runs only for an unwrapped row --
    // never sees one. The wrapper test each plugin applies is therefore the only
    // thing that can recognize it, and it used to hold four provider-neutral types
    // and none of the worker's own: a Goose or Reasonix `agent_status` matched
    // nothing, fell through every branch to `unknown`, and drew the raw-frame card
    // instead of its own row.
    it.each(ALL_PROVIDERS)('classifies a wrapped worker notification for provider %s', (provider) => {
      const status = { type: 'agent_status', text: 'Extension X announced Y' }
      const result = classifyMessage(input(status, wrapper(status), provider))
      expect(result.kind).toBe('notification')
    })

    it.each([
      { type: 'goal_updated', objective: 'Ship it', goal_status: 'active' },
      { type: 'goal_cleared', objective: 'Ship it' },
      { type: 'stop_ignored' },
      { type: 'input_requeued' },
    ])('classifies a wrapped $type', (notification) => {
      const result = classifyMessage(input(notification, wrapper(notification)))
      expect(result.kind).toBe('notification')
    })

    // A wrapper means a consolidated thread, and the plugins resolve those
    // first. Guarding on `!wrapper` keeps that precedence.
    it('yields to a notification thread wrapper', () => {
      const result = classifyMessage(input(statusNotice, wrapper({ type: 'interrupted' })))
      expect(result.kind).toBe('notification')
      expect(result.kind === 'notification' && result.entries).toEqual([
        { kind: 'text', text: 'Interrupted' },
      ])
    })
  })
})

// ---------------------------------------------------------------------------
// messageRowClass
// ---------------------------------------------------------------------------

describe('messageRowClass', () => {
  it('returns messageRowCenter for notification', () => {
    expect(messageRowClass('notification', MessageSource.AGENT)).toBe(chatStyles.messageRowCenter)
  })

  it('returns messageRowEnd for non-meta user messages', () => {
    expect(messageRowClass('user_text', MessageSource.USER)).toBe(chatStyles.messageRowEnd)
    expect(messageRowClass('user_content', MessageSource.USER)).toBe(chatStyles.messageRowEnd)
  })

  it('returns messageRow for assistant_text', () => {
    expect(messageRowClass('assistant_text', MessageSource.AGENT)).toBe(chatStyles.messageRow)
  })

  it('returns messageRow for assistant_thinking', () => {
    expect(messageRowClass('assistant_thinking', MessageSource.AGENT)).toBe(chatStyles.messageRow)
  })

  it('returns messageRow for meta kinds even with USER source', () => {
    expect(messageRowClass('tool_use', MessageSource.USER)).toBe(chatStyles.messageRow)
    expect(messageRowClass('tool_result', MessageSource.USER)).toBe(chatStyles.messageRow)
    expect(messageRowClass('hidden', MessageSource.USER)).toBe(chatStyles.messageRow)
  })
})

// ---------------------------------------------------------------------------
// isMirroredMessageRow
// ---------------------------------------------------------------------------

describe('isMirroredMessageRow', () => {
  it('is true for exactly the rows messageRowClass sends to messageRowEnd', () => {
    // The toolbar's button order reads this predicate and the row class reads it
    // too; a disagreement would reverse the buttons on a row that is not
    // mirrored, which is how the agent rows' new order once leaked into user rows.
    const cases: Array<[Parameters<typeof messageRowClass>[0], MessageSource]> = [
      ['user_text', MessageSource.USER],
      ['user_content', MessageSource.USER],
      ['user_text', MessageSource.AGENT],
      ['assistant_text', MessageSource.AGENT],
      ['assistant_thinking', MessageSource.AGENT],
      ['tool_use', MessageSource.USER],
      ['tool_result', MessageSource.USER],
      ['hidden', MessageSource.USER],
      ['notification', MessageSource.USER],
      ['plan_execution', MessageSource.USER],
    ]
    for (const [kind, source] of cases) {
      expect(isMirroredMessageRow(kind, source))
        .toBe(messageRowClass(kind, source) === chatStyles.messageRowEnd)
    }
  })

  it('mirrors a user message and never an agent one', () => {
    expect(isMirroredMessageRow('user_text', MessageSource.USER)).toBe(true)
    expect(isMirroredMessageRow('assistant_text', MessageSource.AGENT)).toBe(false)
    expect(isMirroredMessageRow('tool_use', MessageSource.USER)).toBe(false)
    expect(isMirroredMessageRow('notification', MessageSource.USER)).toBe(false)
  })
})

// ---------------------------------------------------------------------------
// messageBubbleClass
// ---------------------------------------------------------------------------

describe('messageBubbleClass', () => {
  it('returns systemMessage for notification', () => {
    expect(messageBubbleClass('notification', MessageSource.AGENT)).toBe(chatStyles.systemMessage)
  })

  it('returns bandMessage for assistant_thinking', () => {
    expect(messageBubbleClass('assistant_thinking', MessageSource.AGENT)).toBe(chatStyles.bandMessage)
  })

  it('returns metaMessage for meta kinds', () => {
    expect(messageBubbleClass('tool_use', MessageSource.AGENT)).toBe(chatStyles.metaMessage)
    expect(messageBubbleClass('tool_result', MessageSource.USER)).toBe(chatStyles.metaMessage)
    expect(messageBubbleClass('hidden', MessageSource.AGENT)).toBe(chatStyles.metaMessage)
    expect(messageBubbleClass('result_divider', MessageSource.AGENT)).toBe(chatStyles.metaMessage)
    expect(messageBubbleClass('control_response', MessageSource.USER)).toBe(chatStyles.metaMessage)
  })

  it('returns bandMessage for assistant_text with AGENT source', () => {
    expect(messageBubbleClass('assistant_text', MessageSource.AGENT)).toBe(chatStyles.bandMessage)
  })

  it('gives a message and a thought the SAME content class -- the line style lives on the row', () => {
    expect(messageBubbleClass('assistant_text', MessageSource.AGENT))
      .toBe(messageBubbleClass('assistant_thinking', MessageSource.AGENT))
  })

  it('returns bandMessage for a band kind regardless of source', () => {
    // The band is decided by kind alone, exactly as messageRowChromeClass and the
    // virtualizer's gap decide it -- a source-dependent answer here would let the
    // strip and its content disagree.
    expect(messageBubbleClass('assistant_text', MessageSource.USER)).toBe(chatStyles.bandMessage)
    expect(messageBubbleClass('assistant_thinking', MessageSource.LEAPMUX)).toBe(chatStyles.bandMessage)
  })

  it('returns the fallback bubble for an unclassified AGENT shape', () => {
    // `unknown` renders as a bare raw-text span, so it still needs a container.
    expect(messageBubbleClass('unknown', MessageSource.AGENT)).toBe(chatStyles.agentFallbackMessage)
  })

  it('keeps plan_execution on its own bubble, not a band', () => {
    expect(messageBubbleClass('plan_execution', MessageSource.AGENT)).toBe(chatStyles.planExecutionMessage)
  })

  it('returns userMessage for user_text with USER source', () => {
    expect(messageBubbleClass('user_text', MessageSource.USER)).toBe(chatStyles.userMessage)
  })

  it('returns userMessage for user_content with USER source', () => {
    expect(messageBubbleClass('user_content', MessageSource.USER)).toBe(chatStyles.userMessage)
  })

  it('returns systemMessage for unknown kind with LEAPMUX source', () => {
    expect(messageBubbleClass('unknown', MessageSource.LEAPMUX)).toBe(chatStyles.systemMessage)
  })
})

// ---------------------------------------------------------------------------
// messageRowChromeClass
// ---------------------------------------------------------------------------

describe('messageRowChromeClass', () => {
  it('returns the plain band for an assistant message', () => {
    expect(messageRowChromeClass('assistant_text', MessageSource.AGENT)).toBe(chatStyles.bandRow)
  })

  it('adds the dashed variant for a thought', () => {
    const classes = messageRowChromeClass('assistant_thinking', MessageSource.AGENT).split(' ')
    expect(classes).toContain(chatStyles.bandRow)
    expect(classes).toContain(chatStyles.bandRowThought)
  })

  it('widens a turn-end divider row so its rule can reach both edges', () => {
    expect(messageRowChromeClass('result_divider', MessageSource.AGENT)).toBe(chatStyles.bleedRow)
  })

  it('widens a user message row so its bubble can reach the right edge', () => {
    expect(messageRowChromeClass('user_text', MessageSource.USER)).toBe(chatStyles.bleedRow)
    expect(messageRowChromeClass('user_content', MessageSource.USER)).toBe(chatStyles.bleedRow)
  })

  it('widens exactly the rows that mirror -- never a meta row from the user', () => {
    // The bubble's negative margin and the row's widening must cover the same
    // rows; a tool row sent by the user renders a metaMessage, not a bubble, so
    // widening it would be pointless and could clip nothing into view.
    for (const kind of [
      'tool_use',
      'tool_result',
      'hidden',
      'notification',
    ] as const) {
      expect(messageRowChromeClass(kind, MessageSource.USER)).toBe('')
      expect(isMirroredMessageRow(kind, MessageSource.USER)).toBe(false)
    }
  })

  it('gives a widened row NO band chrome -- it paints no strip of its own', () => {
    for (const [kind, source] of [
      ['result_divider', MessageSource.AGENT],
      ['user_text', MessageSource.USER],
    ] as const) {
      const classes = messageRowChromeClass(kind, source).split(' ')
      expect(classes).not.toContain(chatStyles.bandRow)
      expect(classes).not.toContain(chatStyles.bandRowThought)
    }
  })

  it('returns an empty string for every row that stays inside the gutter', () => {
    for (const kind of [
      'tool_use',
      'tool_result',
      'user_text',
      'user_content',
      'plan_execution',
      'notification',
      'control_response',
      'hidden',
      'unsupported_provider',
      'unknown',
    ] as const) {
      expect(messageRowChromeClass(kind, MessageSource.AGENT)).toBe('')
    }
  })

  it('agrees with messageBubbleClass on which kinds are bands', () => {
    // The strip and the content inside it are chosen by two functions; a
    // disagreement would paint gray behind a bubble or leave a band unpainted.
    // result_divider and a user row bleed WITHOUT being bands, so this checks
    // the band class specifically, not "chrome is non-empty".
    for (const kind of [
      'assistant_text',
      'assistant_thinking',
      'result_divider',
      'tool_use',
      'user_text',
      'plan_execution',
      'notification',
      'unknown',
    ] as const) {
      const isBand = messageRowChromeClass(kind, MessageSource.AGENT).split(' ').includes(chatStyles.bandRow)
      expect(messageBubbleClass(kind, MessageSource.AGENT) === chatStyles.bandMessage).toBe(isBand)
    }
  })

  it('widens a row whenever its bubble runs to the right edge', () => {
    // The invariant the layout rests on: a bubble that bleeds needs its row widened,
    // or paint containment clips the bleed away. Swept over the WHOLE domain, not a
    // sample -- a new kind that reaches the edge without bleedRow would otherwise
    // land as a silently clipped bubble that only a screenshot catches.
    let bleedingBubbles = 0
    for (const kind of ALL_MESSAGE_KINDS) {
      for (const source of ALL_MESSAGE_SOURCES) {
        if (!bubbleRunsToRightEdge(kind, source))
          continue
        bleedingBubbles++
        expect(messageRowChromeClass(kind, source)).toBe(chatStyles.bleedRow)
      }
    }
    // Guard the loop against becoming a no-op if the bubble mapping ever changes.
    expect(bleedingBubbles).toBeGreaterThan(0)
  })
})

describe('messageRowChrome', () => {
  it('joins the base class with the row chrome and reports the band beside it', () => {
    // The four row-mount sites spread this ONE result. Before it existed they each
    // hand-built the class join and looked the band up again, and the streaming tail
    // hardcoded both -- so a row could be measured without the chrome it renders with.
    const chrome = messageRowChrome('base-class', 'assistant_thinking', MessageSource.AGENT)
    expect(chrome.class.split(' ')).toEqual([
      'base-class',
      chatStyles.bandRow,
      chatStyles.bandRowThought,
    ])
    expect(chrome.band).toBe('thought')
  })

  it('emits no stray separator for a row that paints nothing', () => {
    // messageRowChromeClass returns '' for such a row, and a naive join would leave a
    // trailing space -- which reads as an empty class token in the DOM.
    const chrome = messageRowChrome('base-class', 'tool_use', MessageSource.AGENT)
    expect(chrome.class).toBe('base-class')
    expect(chrome.band).toBeUndefined()
  })

  it('drops the separator the other way too, for a row mounted with no base class', () => {
    // The streaming tail passes '' -- it is in flow, so it has no positioning class of
    // its own. A leading space would be the same empty token.
    const chrome = messageRowChrome('', 'assistant_text', MessageSource.AGENT)
    expect(chrome.class).toBe(chatStyles.bandRow)
    expect(chrome.band).toBe('text')
  })

  it('agrees with messageRowChromeClass over the whole domain', () => {
    for (const kind of ALL_MESSAGE_KINDS) {
      for (const source of ALL_MESSAGE_SOURCES) {
        const expected = [
          messageRowChromeClass(kind, source),
        ].filter(Boolean).join(' ')
        expect(messageRowChrome('', kind, source).class).toBe(expected)
      }
    }
  })
})

describe('rowIsWidened', () => {
  // The fact `bubbleRunsToRightEdge` used to recover by splitting a generated
  // class list and testing for one token. Stated as a boolean, both the class
  // builder and the predicate read the same answer, so a composed `bleedRow`
  // cannot silently flip the marker for every row.
  it('agrees with the class the row actually carries', () => {
    const cases: Array<[MessageCategory['kind'], MessageSource]> = [
      ['user_text', MessageSource.USER],
      ['user_content', MessageSource.USER],
      ['plan_execution', MessageSource.AGENT],
      ['result_divider', MessageSource.AGENT],
      ['assistant_text', MessageSource.AGENT],
      ['assistant_thinking', MessageSource.AGENT],
      ['notification', MessageSource.AGENT],
    ]
    for (const [kind, source] of cases) {
      const carriesBleed = messageRowChromeClass(kind, source)
        .split(' ')
        .includes(chatStyles.bleedRow)
      expect(rowIsWidened(kind, source)).toBe(carriesBleed)
    }
  })

  it('is false for a band row, which paints instead of widening', () => {
    expect(rowIsWidened('assistant_thinking', MessageSource.AGENT)).toBe(false)
  })
})

describe('bubbleRunsToRightEdge', () => {
  /**
   * Every cell of the (kind, source) grid whose bubble reaches the panel edge.
   * Written out rather than derived from the same helpers the implementation
   * calls, so the sweep below asserts a DECISION instead of restating the code.
   *
   * `plan_execution` belongs here beside a typed message: the worker persists the
   * plan hand-off with a USER source, and it renders the same end-of-line accent
   * card. `unknown` from a USER source falls to `sourceStyle`, which gives it that
   * card too.
   */
  const FLUSH_RIGHT_CELLS: ReadonlyArray<[MessageCategory['kind'], MessageSource]> = [
    ['user_text', MessageSource.USER],
    ['user_content', MessageSource.USER],
    ['plan_execution', MessageSource.USER],
    ['unknown', MessageSource.USER],
  ]

  it('is true for exactly the cells an end-of-line card occupies', () => {
    const expected = new Set(FLUSH_RIGHT_CELLS.map(([kind, source]) => `${kind}/${source}`))
    for (const kind of ALL_MESSAGE_KINDS) {
      for (const source of ALL_MESSAGE_SOURCES)
        expect(bubbleRunsToRightEdge(kind, source)).toBe(expected.has(`${kind}/${source}`))
    }
  })

  it('runs a plan execution to the same edge as a typed message', () => {
    // The regression this pair guards: the predicate once asked whether the bubble
    // class was `userMessage`, which is one card of the three. A plan execution
    // renders its own accent card, so it kept a whole gutter of space inside a row
    // that messageRowChromeClass had already widened for it.
    expect(bubbleRunsToRightEdge('plan_execution', MessageSource.USER))
      .toBe(bubbleRunsToRightEdge('user_text', MessageSource.USER))
    expect(bubbleRunsToRightEdge('plan_execution', MessageSource.USER)).toBe(true)
  })

  it('leaves a bubble inside the gutter when its row does not mirror', () => {
    // A plan execution the worker did NOT attribute to the user keeps the same
    // bubble class, and messageRowChromeClass leaves that row unwidened. The
    // marker must follow the row, or the stylesheet is the only thing standing
    // between the bubble and a bleed that paint containment clips away.
    for (const source of [MessageSource.AGENT, MessageSource.LEAPMUX, MessageSource.UNSPECIFIED]) {
      expect(messageBubbleClass('plan_execution', source)).toBe(chatStyles.planExecutionMessage)
      expect(messageRowChromeClass('plan_execution', source)).toBe('')
      expect(bubbleRunsToRightEdge('plan_execution', source)).toBe(false)
    }
  })

  it('never reaches the edge from a band row, whatever the source', () => {
    // A band kind is mirrored by a USER source, but its chrome is bandRow and its
    // content stretches -- there is no card to meet an edge. The second condition
    // in the predicate is what excludes it; without it the sweep beside
    // messageRowChromeClass would fail on a bleed with no bleedRow behind it.
    for (const kind of ['assistant_text', 'assistant_thinking'] as const) {
      expect(isMirroredMessageRow(kind, MessageSource.USER)).toBe(true)
      expect(bubbleRunsToRightEdge(kind, MessageSource.USER)).toBe(false)
    }
  })
})
