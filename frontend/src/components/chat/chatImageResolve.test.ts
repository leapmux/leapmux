import type { AgentChatMessage } from '~/generated/proto/leapmux/v1/agent_pb'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { parseMessageContent } from '~/lib/messageParser'
import { testMessageContext } from '~/test-support/messageContext'
import { makeMessage, rawContent } from '~/test-support/messageFactory'
import { classifyMessage, toClassificationInput } from './messageClassifier'
import { resolveMessageForRendering } from './providers/registry'
import './providers/claude/plugin'
import './providers/opencode/plugin'
import './providers/zcode/plugin'
import '~/components/chat/providers'

const { messageToolResultImages, resolveChatImage } = await import('./chatImageResolve')

const PNG = 'iVBORw0KGgo='

function claudeImageMessage(datas: string[], seq = 7n): AgentChatMessage {
  return makeMessage({
    seq,
    spanType: 'mcp__playwright__screenshot',
    agentProvider: AgentProvider.CLAUDE_CODE,
    content: rawContent({
      type: 'user',
      message: {
        role: 'user',
        content: [
          {
            type: 'tool_result',
            tool_use_id: 'r1',
            content: datas.map(data => ({ type: 'image', data, mimeType: 'image/png' })),
          },
        ],
      },
    }),
  })
}

const ref = {
  workerId: 'w1',
  agentId: 'a1',
  seq: 7n,
  imageIndex: 0,
}

describe('messageToolResultImages indexing', () => {
  it('routes through the message provider plugin, keeping wire order', () => {
    expect(messageToolResultImages(claudeImageMessage(['first', 'second'])).map(i => i.data))
      .toEqual(['first', 'second'])
  })

  it('returns an empty list for a message with no images', () => {
    expect(messageToolResultImages(makeMessage({
      content: rawContent({ type: 'user' }),
    }))).toEqual([])
  })

  it('returns an empty list rather than throwing on unparseable content', () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    expect(messageToolResultImages(makeMessage({
      content: new Uint8Array([0xFF, 0xFE]),
    }))).toEqual([])
    warn.mockRestore()
  })
})

/**
 * Classification and extraction read the SAME resolved payload.
 *
 * An image tab addresses a picture by its index in the row the transcript drew, so the
 * two have to read one payload. This reader resolved the payload for the extraction
 * and classified the ORIGINAL bytes, and the categories a provider's own
 * `resolveMessage` changes then disagreed: an Agent Client Protocol result that
 * arrives inside its native wrapper classified as `unknown` on the raw envelope, the
 * extractor was handed that category, and every picture on the row disappeared.
 */
describe('messageToolResultImages over a resolved payload', () => {
  const inner = {
    sessionUpdate: 'tool_call_update',
    toolCallId: 'c1',
    status: 'completed',
    kind: 'execute',
    rawInput: { command: 'screenshot' },
    content: [
      {
        type: 'content',
        content: { type: 'image', mimeType: 'image/png', data: PNG },
      },
    ],
  }

  function acpMessage(content: unknown): AgentChatMessage {
    return makeMessage({
      agentProvider: AgentProvider.GROK_BUILD,
      spanId: 'c1',
      content: rawContent(content),
    })
  }

  it('reads a wrapped result into the same images as the unwrapped one', () => {
    // The two messages state ONE call. `unwrapACPResult` is the single reader of the
    // native envelope, so the row and its pictures cannot depend on which form the
    // daemon sent.
    const wrapped = messageToolResultImages(acpMessage({
      id: 'n1',
      role: 'result',
      seq: 3,
      content: inner,
    }))
    // The picture itself, before the two readings are compared: two readings that
    // each lost it agree on an empty list, and the comparison alone pins nothing.
    expect(wrapped.map(source => source.data)).toEqual([PNG])
    expect(wrapped).toEqual(messageToolResultImages(acpMessage(inner)))
  })

  it('reads a wrapped result into the row the transcript classified', () => {
    const message = acpMessage({
      id: 'n1',
      role: 'result',
      seq: 3,
      content: inner,
    })
    const resolved = resolveMessageForRendering(parseMessageContent(message), AgentProvider.GROK_BUILD)
    // The transcript classifies the RESOLVED payload, which is the row the reader
    // clicked. The resolver must reach the same one.
    expect(classifyMessage(toClassificationInput(resolved, message)).kind).toBe('tool_use')
    expect(messageToolResultImages(message).map(source => source.data)).toEqual([PNG])
  })
})

describe('messageToolResultImages', () => {
  it('picks the image at the index', () => {
    expect(messageToolResultImages(claudeImageMessage(['first', 'second']))[1]?.data).toBe('second')
  })

  it('is null when the index is past the end', () => {
    expect(messageToolResultImages(claudeImageMessage(['only']))[3]).toBeUndefined()
  })
})

describe('resolveChatImage', () => {
  it('uses supplemental images found while it loads the paired request', async () => {
    const uri = 'zcode-artifact://session/picture'
    const original = {
      type: 'tool.updated',
      payload: {
        kind: 'result',
        toolCallId: 'image-call',
        result: {
          success: true,
          content: 'The picture is attached.',
          display: { kind: 'mcp_tool', serverName: 'probe', toolName: 'picture' },
        },
      },
    }
    const message = makeMessage({
      id: 'image-result',
      seq: 7n,
      spanId: 'image-call',
      spanType: 'mcp__probe__picture',
      agentProvider: AgentProvider.ZCODE,
      content: rawContent(original),
    })
    const updated = makeMessage({
      ...message,
      supplementalRevision: 1n,
      supplementalContent: rawContent({
        provider: {
          type: original.type,
          payload: { kind: 'result', toolCallId: 'image-call' },
          nativeTool: {
            id: 'part',
            sessionId: 'session',
            messageId: 'message',
            data: {
              type: 'tool',
              callID: 'image-call',
              tool: 'mcp__probe__picture',
              state: {
                status: 'completed',
                input: {},
                metadata: {
                  modelContentLayout: [
                    { type: 'attachment', attachmentIndex: 0 },
                  ],
                },
                attachments: [
                  {
                    type: 'file',
                    sessionID: 'session',
                    messageID: 'message',
                    mime: 'image/png',
                    url: uri,
                  },
                ],
              },
            },
          },
          outputFiles: { [uri]: `data:image/png;base64,${PNG}` },
        },
      }),
    })
    const context = testMessageContext({
      fetchMessage: async () => message,
      fetchSpan: async () => [updated],
    })
    const result = await resolveChatImage(ref, context)
    expect(result).toEqual({
      status: 'ready',
      source: { url: `data:image/png;base64,${PNG}`, mimeType: 'image/png' },
    })
    expect(message.supplementalRevision).toBe(0n)
  })

  it('resolves from the loaded window without fetching', async () => {
    const fetchMessage = vi.fn(async () => undefined)
    const result = await resolveChatImage(ref, testMessageContext({
      messageBySeq: () => claudeImageMessage([PNG]),
      fetchMessage,
    }))
    expect(result).toEqual({
      status: 'ready',
      source: { data: PNG, mimeType: 'image/png' },
    })
    expect(fetchMessage).not.toHaveBeenCalled()
  })

  it('fetches when the message is outside the loaded window', async () => {
    const fetchMessage = vi.fn(async () => claudeImageMessage([PNG]))
    const result = await resolveChatImage(ref, testMessageContext({ fetchMessage }))
    expect(result.status).toBe('ready')
    expect(fetchMessage).toHaveBeenCalledWith(7n, expect.any(AbortSignal))
  })

  it('reports `gone` for a message the worker no longer has', async () => {
    // A definitive absence: the row was deleted or the seqs moved. Retrying
    // cannot help, and the tab has to say so rather than spin.
    expect(await resolveChatImage(ref, testMessageContext())).toEqual({ status: 'gone' })
  })

  it('reports `gone` when the message exists but holds no image at that index', async () => {
    const result = await resolveChatImage({ ...ref, imageIndex: 4 }, testMessageContext({
      messageBySeq: () => claudeImageMessage([PNG]),
    }))
    expect(result).toEqual({ status: 'gone' })
  })

  it('reports a retryable error when the fetch itself fails', async () => {
    const result = await resolveChatImage(ref, testMessageContext({
      fetchMessage: async () => {
        throw new Error('channel closed')
      },
    }))
    expect(result).toEqual({ status: 'error', message: 'channel closed' })
  })

  it('reports `gone` for the optimistic-local seq sentinel, without fetching', async () => {
    // Seq 0 means the row was never persisted, so no worker message can carry
    // it. That is not an error state to retry.
    const fetchMessage = vi.fn(async () => undefined)
    expect(await resolveChatImage({ ...ref, seq: 0n }, testMessageContext({ fetchMessage })))
      .toEqual({ status: 'gone' })
    expect(fetchMessage).not.toHaveBeenCalled()
  })
})
