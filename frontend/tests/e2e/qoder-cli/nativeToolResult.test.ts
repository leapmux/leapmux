import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { qoderNativeToolResult, readQoderToolResult } from './nativeToolResult'

function frame(content: unknown, callId = 'call', isError = false): unknown {
  return {
    type: 'user',
    message: {
      role: 'user',
      content: [
        {
          type: 'tool_result',
          tool_use_id: callId,
          content,
          is_error: isError,
        },
      ],
    },
  }
}

describe('qoderNativeToolResult', () => {
  it('reads the exact native result without a Worker span assumption', () => {
    expect(qoderNativeToolResult([
      frame('native text'),
    ], 'call').text).toBe('native text')
    expect(qoderNativeToolResult([
      frame([
        { type: 'text', text: 'first' },
        { type: 'text', text: 'last' },
      ]),
    ], 'call').text).toBe('firstlast')
  })

  it('keeps empty native text', () => {
    expect(qoderNativeToolResult([
      frame(''),
    ], 'call').text).toBe('')
  })

  it('rejects a repeated, foreign, or failed result', () => {
    expect(() => qoderNativeToolResult([
      frame('a'),
      frame('b'),
    ], 'call')).toThrow('successful')
    expect(() => qoderNativeToolResult([
      frame('a', 'other'),
    ], 'call')).toThrow('successful')
    expect(() => qoderNativeToolResult([
      frame('a', 'call', true),
    ], 'call')).toThrow('successful')
  })

  it.each([
    null,
    false,
    [],
    [
      { type: 'image', data: 'not-text' },
    ],
    [
      { type: 'text', text: 0 },
    ],
  ].map(content => ({ content })))('rejects invalid or nontext content: %j', ({ content }) => {
    expect(() => qoderNativeToolResult([
      frame(content),
    ], 'call')).toThrow('text')
  })
})

describe('readQoderToolResult', () => {
  const reminder = (text: string) => `\n\n<system-reminder>\n${text}\n</system-reminder>`
  const agentTypes = reminder('Available agent types for the Agent tool:\n- Explore: Fast read-only search agent.\n\nWhen you launch multiple agents, send them in a single message.')

  function read(content: unknown): string {
    const request: MockModelRequestRecord = {
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: {
        messages: [
          { role: 'tool', tool_call_id: 'other', content: 'another result' },
          { role: 'tool', tool_call_id: 'call', content },
        ],
      },
    }
    return readQoderToolResult(request, 'call').text
  }

  it.each([
    { title: 'one reminder', content: `output${agentTypes}`, text: 'output' },
    { title: 'several reminders', content: `output${agentTypes}${reminder('The date changed.')}`, text: 'output' },
    { title: 'a reminder after an empty output', content: agentTypes, text: '' },
    { title: 'a reminder after an output that ends with a line break', content: `output\n${agentTypes}`, text: 'output\n' },
  ])('removes $title from the end of the output', ({ content, text }) => {
    expect(read(content)).toBe(text)
  })

  it.each([
    { title: 'an output without a reminder', content: 'output' },
    { title: 'an empty output', content: '' },
    { title: 'a reminder inside the output', content: `first${agentTypes}\nlast` },
    { title: 'an end tag without its start tag', content: 'output\n</system-reminder>' },
    { title: 'a start tag without its end tag', content: 'output\n\n<system-reminder>\ncut off' },
  ])('keeps $title', ({ content }) => {
    expect(read(content)).toBe(content)
  })

  it('requires one result for the exact call', () => {
    expect(() => readQoderToolResult({
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: { messages: [] },
    }, 'call'))
      .toThrow('contains 0 results for call')
  })
})
