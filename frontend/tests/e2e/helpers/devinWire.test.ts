import type { DevinChatRequest } from './devinWire'
import { describe, expect, it } from 'vitest'
import { connectEndOfStream, connectFrame } from './connectFrames'
import { encodeTestChat, encodeTestJudgment, readTestAnswer } from './devinTestFrames'
import {
  decodeDevinChatRequest,
  decodeDevinJudgmentRequest,
  DEVIN_JUDGE_MODEL,
  devinChatCompletionsBody,
  devinJudgmentBody,
  devinRequestKey,
  encodeDevinChatDelta,
  encodeDevinJudgment,
  encodeDevinModelConfigs,
  encodeDevinTeamSettings,
  encodeDevinUserStatus,
  encodeDevinWebSearch,
} from './devinWire'
import { concatBytes, descend, encodeLengthDelimited, encodeStringField, encodeVarintField, protobufNumber, protobufRepeated, protobufString, readProtobufFields } from './protobufWire'

function text(bytes: Uint8Array | undefined): string | undefined {
  return bytes === undefined
    ? undefined
    : new TextDecoder().decode(bytes)
}

describe('decodeDevinChatRequest', () => {
  it('reads the model, the system prompt, the conversation and the tools', () => {
    const request = decodeDevinChatRequest(encodeTestChat({
      model: 'm',
      system: 'You are Devin.',
      messages: [
        {
          role: 'user',
          text: 'see this',
          images: [
            { data: 'aGk=', mimeType: 'image/png' },
          ],
        },
        {
          role: 'assistant',
          text: '',
          thinking: 'hm',
          toolCalls: [
            {
              id: 'c1',
              name: 'read',
              args: '{"file_path":"/a"}',
              custom: false,
            },
          ],
        },
        { role: 'tool', text: 'alpha', toolCallID: 'c1' },
      ],
      tools: [
        { name: 'read', description: 'Reads a file', schema: '{"type":"object"}' },
        { name: 'apply_patch', custom: true },
      ],
    }))
    expect(request).toEqual({
      model: 'm',
      system: 'You are Devin.',
      messages: [
        {
          role: 'user',
          text: 'see this',
          toolCalls: [],
          images: [
            { data: 'aGk=', mimeType: 'image/png' },
          ],
        },
        {
          role: 'assistant',
          text: '',
          thinking: 'hm',
          toolCalls: [
            {
              id: 'c1',
              name: 'read',
              args: '{"file_path":"/a"}',
              custom: false,
            },
          ],
          images: [],
        },
        {
          role: 'tool',
          text: 'alpha',
          toolCallID: 'c1',
          toolCalls: [],
          images: [],
        },
      ],
      tools: [
        {
          name: 'read',
          description: 'Reads a file',
          schema: { type: 'object' },
          custom: false,
        },
        { name: 'apply_patch', description: '', custom: true },
      ],
    })
  })

  it('refuses a request without a model, and a message of an unknown source', () => {
    expect(() => decodeDevinChatRequest(new Uint8Array(0))).toThrow('states no model')
    const stranger = concatBytes([
      encodeStringField(21, 'm'),
      encodeLengthDelimited(3, encodeVarintField(2, 9)),
    ])
    expect(() => decodeDevinChatRequest(stranger)).toThrow('unknown source: 9')
    expect(() => decodeDevinChatRequest(concatBytes([
      encodeStringField(21, 'm'),
      encodeLengthDelimited(3, encodeStringField(3, 'x')),
    ]))).toThrow('unknown source: undefined')
  })

  it('refuses malformed bytes', () => {
    expect(() => decodeDevinChatRequest(Uint8Array.from([0x1A, 0x7F]))).toThrow('truncated')
  })
})

describe('devinChatCompletionsBody', () => {
  const request: DevinChatRequest = {
    model: 'm',
    system: '',
    messages: [],
    tools: [],
  }
  const message = { text: '', toolCalls: [], images: [] }

  it('states the conversation as Chat Completions rows', () => {
    expect(devinChatCompletionsBody({
      model: 'm',
      system: 'S',
      messages: [
        {
          ...message,
          role: 'user',
          text: 'see',
          images: [
            { data: 'aGk=', mimeType: 'image/png' },
          ],
        },
        {
          ...message,
          role: 'user',
          images: [
            { data: 'aGk=', mimeType: 'image/png' },
          ],
        },
        {
          ...message,
          role: 'assistant',
          thinking: 'hm',
          toolCalls: [
            { id: 'c1', name: 'read', args: '{}' },
            {
              id: 'c2',
              name: 'apply_patch',
              args: '*** Begin Patch',
              custom: true,
            },
          ],
        },
        {
          ...message,
          role: 'tool',
          text: 'out',
          toolCallID: 'c1',
        },
      ],
      tools: [
        {
          name: 'read',
          description: 'd',
          schema: { type: 'object' },
          custom: false,
        },
        { name: 'bare', description: '', custom: false },
        { name: 'apply_patch', description: 'p', custom: true },
      ],
    })).toEqual({
      model: 'm',
      stream: true,
      messages: [
        { role: 'system', content: 'S' },
        {
          role: 'user',
          content: [
            { type: 'text', text: 'see' },
            {
              type: 'image_url',
              image_url: { url: 'data:image/png;base64,aGk=' },
            },
          ],
        },
        {
          role: 'user',
          content: [
            {
              type: 'image_url',
              image_url: { url: 'data:image/png;base64,aGk=' },
            },
          ],
        },
        {
          role: 'assistant',
          content: '',
          reasoning_content: 'hm',
          tool_calls: [
            {
              id: 'c1',
              type: 'function',
              function: { name: 'read', arguments: '{}' },
            },
            {
              id: 'c2',
              type: 'custom',
              custom: { name: 'apply_patch', input: '*** Begin Patch' },
            },
          ],
        },
        { role: 'tool', content: 'out', tool_call_id: 'c1' },
      ],
      tools: [
        {
          type: 'function',
          function: {
            name: 'read',
            description: 'd',
            parameters: { type: 'object' },
          },
        },
        {
          type: 'function',
          function: { name: 'bare', description: '', parameters: {} },
        },
        {
          type: 'custom',
          custom: { name: 'apply_patch', description: 'p' },
        },
      ],
    })
  })

  it.each([
    '<system_info>\nThe following',
    '<available_skills>\nThe following',
    '\n<rules type="always-on">',
    '<planning_guidance>\nYou are in Plan mode',
    'The session mode has changed: you are now in the \'Plan\' mode.',
  ])('gives the developer role to the context that the CLI adds: %j', (context) => {
    const body = devinChatCompletionsBody({
      ...request,
      messages: [
        { ...message, role: 'user', text: context },
      ],
    })
    expect(body.messages).toEqual([
      { role: 'developer', content: context },
    ])
  })

  it.each([
    'Explain <system_info> to me',
    '<system_information>',
    '<subagent_completion_notification>\nThe subagent finished.',
    'The session mode',
  ])('keeps the user role of a message that is no context: %j', (prompt) => {
    const body = devinChatCompletionsBody({
      ...request,
      messages: [
        { ...message, role: 'user', text: prompt },
      ],
    })
    expect(body.messages).toEqual([
      { role: 'user', content: prompt },
    ])
  })
})

describe('the judgment of a tool call', () => {
  it('reads the judged call and puts it behind the conversation', () => {
    const request = decodeDevinJudgmentRequest(encodeTestJudgment('exec', '{"command":"ls"}', [
      { role: 'user', text: 'list' },
    ]))
    expect(request).toMatchObject({ toolName: 'exec', args: '{"command":"ls"}' })
    expect(devinJudgmentBody(request)).toMatchObject({
      model: DEVIN_JUDGE_MODEL,
      messages: [
        { role: 'user', content: 'list' },
        {
          role: 'assistant',
          tool_calls: [
            {
              function: { name: 'exec', arguments: '{"command":"ls"}' },
            },
          ],
        },
      ],
      tools: [],
    })
  })

  it('refuses a request without a tool call', () => {
    expect(() => decodeDevinJudgmentRequest(new Uint8Array(0))).toThrow('states no tool call')
  })

  it('states the verdict by its number', () => {
    const bytes = encodeDevinJudgment('deny', 'It removes a file.')
    expect(protobufNumber(readProtobufFields(descend(bytes, [1])!), 1)).toBe(3)
    expect(text(descend(bytes, [1, 2]))).toBe('It removes a file.')
  })
})

describe('devinRequestKey', () => {
  it('reads the API key of the metadata', () => {
    expect(devinRequestKey(encodeTestChat({ model: 'm', apiKey: 'key', messages: [] }))).toBe('key')
    expect(devinRequestKey(encodeTestChat({ model: 'm', messages: [] }))).toBeUndefined()
    expect(devinRequestKey(Uint8Array.from([0xFF]))).toBeUndefined()
  })
})

describe('encodeDevinChatDelta', () => {
  it('states each part of one answer', () => {
    const stream = concatBytes([
      connectFrame(encodeDevinChatDelta({ messageID: 'id', thinking: 'hm' }, 1_797_000_000)),
      connectFrame(encodeDevinChatDelta({ text: 'hello' }, 1_797_000_000)),
      connectFrame(encodeDevinChatDelta({
        toolCalls: [
          { id: 'c1', name: 'exec', args: '{}' },
          {
            id: 'c2',
            name: 'apply_patch',
            args: 'raw',
            custom: true,
          },
        ],
      }, 1_797_000_000)),
      connectFrame(encodeDevinChatDelta({
        stop: 'tool_use',
        usage: {
          input: 5,
          output: 4,
          cacheRead: 3,
          cacheWrite: 0,
        },
      }, 1_797_000_000)),
      connectEndOfStream(),
    ])
    expect(readTestAnswer(stream)).toEqual({
      thinking: ['hm'],
      texts: ['hello'],
      toolCalls: [
        {
          id: 'c1',
          name: 'exec',
          args: '{}',
          custom: false,
        },
        {
          id: 'c2',
          name: 'apply_patch',
          args: 'raw',
          custom: true,
        },
      ],
      stop: 10,
      usage: {
        input: 5,
        output: 4,
        cacheRead: 3,
        cacheWrite: 0,
      },
      trailers: {},
    })
  })

  it('states an empty text, which differs from no text', () => {
    expect(readTestAnswer(connectFrame(encodeDevinChatDelta({ text: '' }, 1))).texts).toEqual([''])
    expect(readTestAnswer(connectFrame(encodeDevinChatDelta({}, 1))).texts).toEqual([])
  })
})

describe('the account', () => {
  it('lists each variant with its family, its effort and its speed', () => {
    const bytes = encodeDevinModelConfigs({
      models: [
        {
          uid: 'a-high-fast',
          label: 'A High Fast',
          family: 'a',
          familyLabel: 'A',
          effort: 'High',
          effortOrder: 3,
          fast: true,
          images: false,
        },
        {
          uid: 'plain',
          label: 'Plain',
          family: 'plain',
          familyLabel: 'Plain',
          isDefault: true,
        },
      ],
      defaultModel: 'plain',
      subagentModel: 'a-high-fast',
    })
    const fields = readProtobufFields(bytes)
    const [fast, plain] = protobufRepeated(fields, 1)
    expect(text(descend(fast!, [22]))).toBe('a-high-fast')
    expect(text(descend(fast!, [23, 23]))).toBe('a')
    expect(protobufNumber(readProtobufFields(fast!), 5)).toBeUndefined()
    const controls = protobufRepeated(readProtobufFields(descend(fast!, [30])!), 2).map(control => protobufString(readProtobufFields(control), 1))
    expect(controls).toEqual(['Effort', 'Fast Mode'])
    expect(protobufNumber(readProtobufFields(plain!), 5)).toBe(1)
    expect(protobufNumber(readProtobufFields(plain!), 31)).toBe(1)
    expect(protobufRepeated(readProtobufFields(descend(plain!, [30])!), 2)).toEqual([])
    expect(text(descend(bytes, [3, 3]))).toBe('plain')
    expect(protobufString(fields, 4)).toBe('a-high-fast')
  })

  it('states the quota at the fields that the Worker reads', () => {
    const status = descend(encodeDevinUserStatus({
      dailyRemainingPercent: 73,
      weeklyRemainingPercent: 0,
      dailyReset: 1_797_500_000,
      weeklyReset: 1_797_900_000,
    }, 1_797_000_000), [1, 13])!
    const fields = readProtobufFields(status)
    expect([14, 15, 17, 18].map(field => protobufNumber(fields, field))).toEqual([73, 0, 1_797_500_000, 1_797_900_000])
  })

  it('keeps attribution off, because a failed attribution reverts an edit', () => {
    expect(protobufNumber(readProtobufFields(encodeDevinTeamSettings(1)), 28)).toBeUndefined()
  })

  it('states the pages of a web search', () => {
    const [page] = protobufRepeated(readProtobufFields(encodeDevinWebSearch([
      { url: 'https://example.invalid/a', title: 'A', summary: 'S' },
    ])), 1)
    expect([1, 4, 7].map(field => text(descend(page!, [field])))).toEqual(['https://example.invalid/a', 'A', 'S'])
    expect(encodeDevinWebSearch([])).toHaveLength(0)
  })
})
