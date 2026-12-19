import { describe, expect, it } from 'vitest'
import { mcpProbeServer } from './mcpProbeServer'
import { createOpenCodeEnvironment, openCodeNativeConfig } from './openCodeEnvironment'

const echoServer = mcpProbeServer('echo_probe', '/srv/echo.mjs')
const provider = {
  baseURL: 'http://127.0.0.1:4567/v1',
  modelKey: 'unit-key',
  providerID: 'unit-provider',
  models: [
    { id: 'first-model', name: 'First' },
    { id: 'second-model', name: 'Second' },
  ],
}

describe('createOpenCodeEnvironment', () => {
  it('gives the provider its canonical configuration', () => {
    const env = createOpenCodeEnvironment({ ...provider, mcpEchoServer: echoServer })
    expect(JSON.parse(env.OPENCODE_CONFIG_CONTENT!)).toEqual(openCodeNativeConfig(provider, echoServer))
  })

  it('closes the project configuration, and automatic updates', () => {
    expect(createOpenCodeEnvironment({ ...provider, mcpEchoServer: echoServer })).toMatchObject({
      OPENCODE_DISABLE_PROJECT_CONFIG: 'true',
      OPENCODE_DISABLE_AUTOUPDATE: 'true',
    })
  })

  // Each scan otherwise walks from the working directory up to the root of the file system, and so reaches the run root.
  it('turns off the external skill scan', () => {
    expect(createOpenCodeEnvironment({ ...provider, mcpEchoServer: echoServer })).toMatchObject({
      OPENCODE_DISABLE_EXTERNAL_SKILLS: 'true',
    })
  })
})

describe('openCodeNativeConfig', () => {
  it('restricts models to the mock provider and supplies native model references', () => {
    expect(openCodeNativeConfig(provider, echoServer)).toMatchObject({
      model: { providerID: 'unit-provider', model: 'first-model' },
      policies: [
        { action: 'provider.use', resource: '*', effect: 'deny' },
        { action: 'provider.use', resource: 'unit-provider', effect: 'allow' },
      ],
      providers: {
        'unit-provider': {
          package: '@opencode/ai/providers/openai-compatible',
          settings: { apiKey: 'unit-key', baseURL: provider.baseURL },
          models: {
            'first-model': {
              capabilities: {
                input: ['text', 'image', 'pdf'],
              },
            },
          },
        },
      },
      mcp: {
        servers: {
          echo_probe: {
            type: 'local',
            command: [echoServer.command, '/srv/echo.mjs'],
          },
        },
      },
    })
  })

  it('keeps a nonreasoning model free of variants and refuses an absent default', () => {
    expect(openCodeNativeConfig({
      ...provider,
      models: [
        { id: 'plain', name: 'Plain', reasoning: false },
      ],
    }, echoServer)).toMatchObject({
      providers: {
        'unit-provider': {
          models: {
            plain: { variants: [] },
          },
        },
      },
    })
    expect(() => openCodeNativeConfig({ ...provider, models: [] }, echoServer)).toThrow('needs at least one model')
  })
})
