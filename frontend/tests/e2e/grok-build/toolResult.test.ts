import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { readGrokToolResult } from './toolResult'

function request(content: string): MockModelRequestRecord {
  return {
    protocol: 'openai-chat-completions',
    path: '/v1/chat/completions',
    body: {
      messages: [
        { role: 'tool', tool_call_id: 'native-call', content },
      ],
    },
  }
}

describe('readGrokToolResult', () => {
  it('decodes the JSON string literal of the native result once', () => {
    expect(readGrokToolResult(request(JSON.stringify('exit: 0\n"quoted"\n')), 'native-call')).toBe('exit: 0\n"quoted"\n')
    expect(readGrokToolResult(request(JSON.stringify(JSON.stringify('nested'))), 'native-call')).toBe('"nested"')
  })

  it.each([
    'exit: 0\nRAW_OUTPUT\n',
    '7',
    '{"text":"exit: 0\\n"}',
    '"exit: 0\\nUNTERMINATED',
  ])('refuses a native result that is no JSON string literal: %j', (content) => {
    expect(() => readGrokToolResult(request(content), 'native-call')).toThrow('no JSON string literal')
  })

  it('refuses a result of another call', () => {
    expect(() => readGrokToolResult(request(JSON.stringify('text')), 'another-call')).toThrow('0 results')
  })
})
