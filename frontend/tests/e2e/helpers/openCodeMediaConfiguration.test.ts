import { describe, expect, it } from 'vitest'
import { GEMINI_MODEL_ID, MOCK_PROVIDER_IDS } from './mockAgentEnvironment'
import { OPENCODE_MEDIA_MODEL_ALIAS, openCodeMediaConfiguration } from './openCodeMediaConfiguration'

describe('openCodeMediaConfiguration', () => {
  function configuration(input: unknown = ['text', 'image'], extra: Record<string, unknown> = {}, endpoint = 'http://127.0.0.1:4321/v1') {
    return {
      model: { providerID: MOCK_PROVIDER_IDS.openCode, model: 'original' },
      providers: {
        [MOCK_PROVIDER_IDS.openCode]: {
          settings: { apiKey: 'private-credential', baseURL: endpoint },
          models: {
            original: {
              modelID: 'original',
              settings: {},
              ...extra,
              capabilities: {
                input,
                output: ['text'],
              },
            },
          },
        },
      },
    }
  }

  it('adds a native Google alias without changing the configured text model', () => {
    const original = configuration()
    const before = structuredClone(original)
    expect(openCodeMediaConfiguration(original, ['audio'])).toEqual({
      textModelID: `${MOCK_PROVIDER_IDS.openCode}/original`,
      configuration: {
        providers: {
          [MOCK_PROVIDER_IDS.openCode]: {
            models: {
              [OPENCODE_MEDIA_MODEL_ALIAS]: {
                modelID: GEMINI_MODEL_ID,
                name: 'LeapMux media fixture',
                package: '@opencode/ai/providers/google',
                settings: { baseURL: 'http://127.0.0.1:4321/v1beta' },
                capabilities: {
                  input: ['text', 'image', 'audio'],
                  output: ['text'],
                },
                variants: [],
              },
            },
          },
        },
      },
    })
    expect(original).toEqual(before)
  })

  it('adds each requested input once', () => {
    expect(openCodeMediaConfiguration(configuration(['text', 'video']), ['audio', 'video']).configuration).toMatchObject({
      providers: {
        [MOCK_PROVIDER_IDS.openCode]: {
          models: {
            [OPENCODE_MEDIA_MODEL_ALIAS]: {
              capabilities: {
                input: ['text', 'video', 'audio'],
              },
            },
          },
        },
      },
    })
  })

  it.each([
    null,
    {},
    {
      model: { providerID: 'external', model: 'original' },
    },
  ])('refuses a missing private native model: %j', (value) => {
    expect(() => openCodeMediaConfiguration(value, ['audio'])).toThrow('private mock model')
  })

  it.each([
    null,
    'text',
    ['text', 42],
  ])('refuses invalid native input capabilities: %j', (input) => {
    expect(() => openCodeMediaConfiguration(configuration(input), ['audio'])).toThrow('input capabilities')
  })

  it('refuses a different native wire model and an existing alias', () => {
    expect(() => openCodeMediaConfiguration(configuration(['text'], { modelID: 'another' }), ['audio'])).toThrow('wire model')
    const original = configuration()
    const provider = original.providers[MOCK_PROVIDER_IDS.openCode]
    expect(() => openCodeMediaConfiguration({
      ...original,
      providers: {
        [MOCK_PROVIDER_IDS.openCode]: {
          ...provider,
          models: { ...provider.models, [OPENCODE_MEDIA_MODEL_ALIAS]: {} },
        },
      },
    }, ['audio'])).toThrow('alias already exists')
  })

  it.each([
    'https://localhost:4321/v1',
    'http://example.com/v1',
    'http://user:secret@localhost:4321/v1',
    'http://localhost:4321/v1?key=value',
    'http://localhost:4321/another',
  ])('refuses an unsafe native endpoint: %j', (endpoint) => {
    expect(() => openCodeMediaConfiguration(configuration(['text'], {}, endpoint), ['audio'])).toThrow('OpenCode media fixture')
  })
})
