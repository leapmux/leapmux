import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { describe, expect, it } from 'vitest'
import { clarifyAnswers } from './questionResult'

describe('clarifyAnswers', () => {
  const request = (content: string) => ({
    protocol: 'openai-chat-completions',
    body: {
      messages: [
        { role: 'tool', tool_call_id: 'ask', content },
      ],
    },
  }) as MockModelRequestRecord

  it('returns the answers and no offered choice', () => {
    const result = {
      responses: [
        {
          question: 'Route?',
          choices_offered: ['First', 'Second'],
          user_response: 'Second',
        },
        {
          question: 'Sizes?',
          choices_offered: ['S', 'M'],
          user_response: ['S', 'M'],
        },
      ],
    }
    expect(clarifyAnswers(request(JSON.stringify(result)), 'ask')).toBe('"Second"\n["S","M"]')
  })

  it.each([
    { result: '{}', message: 'states no responses' },
    { result: '[]', message: 'states no responses' },
    { result: '{"responses":["text"]}', message: 'is no object' },
  ])('refuses the result $result', ({ result, message }) => {
    expect(() => clarifyAnswers(request(result), 'ask')).toThrow(message)
  })
})
