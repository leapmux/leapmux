import { describe, expect, it } from 'vitest'
import { claudeContextUsageFromMessage } from './sessionMetadata'

function reading(message: Record<string, unknown>) {
  return claudeContextUsageFromMessage({
    rawText: '',
    topLevel: null,
    parentObject: { type: 'assistant', message },
    wrapper: null,
  })
}

describe('claudeContextUsageFromMessage', () => {
  it('reads the input and the cache counts of an answer', () => {
    expect(reading({
      model: 'claude-opus-5-6',
      usage: {
        input_tokens: 10,
        cache_creation_input_tokens: 20,
        cache_read_input_tokens: 30,
        output_tokens: 5,
      },
    }))
      .toEqual({ inputTokens: 10, cacheCreationInputTokens: 20, cacheReadInputTokens: 30 })
  })

  it('reads an answer whose whole input comes from the cache', () => {
    expect(reading({
      usage: { input_tokens: 0, cache_read_input_tokens: 12_000 },
    }))
      .toEqual({ inputTokens: 0, cacheCreationInputTokens: 0, cacheReadInputTokens: 12_000 })
  })

  it('finds no reading in the message that Claude Code writes for a local command', () => {
    expect(reading({
      model: '<synthetic>',
      usage: {
        input_tokens: 0,
        cache_creation_input_tokens: 0,
        cache_read_input_tokens: 0,
        output_tokens: 0,
      },
    })).toBeNull()
  })

  it.each([
    undefined,
    null,
    {},
    { input_tokens: '10' },
  ])('finds no reading in the usage %j', (usage) => {
    expect(reading({ usage })).toBeNull()
  })
})
