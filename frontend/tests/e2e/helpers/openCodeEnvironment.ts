import type { McpProbeServer } from './mcpProbeServer'
import { MOCK_MODEL_PRICE } from './mockModelScript'

/** One model of the mock provider block: its identifier and the name that a model menu shows. */
export interface OpenCodeModel {
  id: string
  name: string
  /**
   * Whether the model reasons, and so takes each reasoning variant. Absent means true. A model that does not reason
   * declares no variant, so a spec can switch to a model that offers no effort.
   */
  reasoning?: boolean
}

/** The isolated mock provider for OpenCode. */
export interface OpenCodeProviderOptions {
  /** The OpenAI-compatible base URL of the mock, which ends in `/v1`. */
  baseURL: string
  modelKey: string
  /** The provider identifier, which no public catalog may hold. */
  providerID: string
  /** The models of the provider. The first one is the default model. */
  models: readonly OpenCodeModel[]
}

export interface OpenCodeEnvironmentOptions extends OpenCodeProviderOptions {
  mcpEchoServer: McpProbeServer
}

/** The reasoning variants of each mock model. */
const REASONING_VARIANTS = [
  'low',
  'medium',
  'high',
  'xhigh',
  'max',
] as const

/** Use the inline mock provider and ignore the project configuration. */
export function createOpenCodeEnvironment(options: OpenCodeEnvironmentOptions): Record<string, string> {
  return {
    OPENCODE_CONFIG_CONTENT: JSON.stringify(openCodeNativeConfig(options, options.mcpEchoServer)),
    OPENCODE_DISABLE_PROJECT_CONFIG: 'true',
    OPENCODE_DISABLE_AUTOUPDATE: 'true',
    // An external skill could load instructions from a directory above the test repository.
    OPENCODE_DISABLE_EXTERNAL_SKILLS: 'true',
  }
}

/** Canonical OpenCode v2 configuration for the isolated mock profile. */
export function openCodeNativeConfig(provider: OpenCodeProviderOptions, mcpEchoServer: McpProbeServer): Record<string, unknown> {
  const first = provider.models[0]
  if (!first)
    throw new Error('The OpenCode native provider needs at least one model.')
  return {
    update: 'disable',
    formatter: false,
    lsp: false,
    default_agent: 'build',
    experimental: { todo: true },
    model: { providerID: provider.providerID, model: first.id },
    policies: [
      { action: 'provider.use', resource: '*', effect: 'deny' },
      { action: 'provider.use', resource: provider.providerID, effect: 'allow' },
    ],
    compaction: {
      keep: { tokens: 0 },
    },
    mcp: {
      servers: {
        [mcpEchoServer.name]: {
          type: 'local',
          command: [mcpEchoServer.command, ...mcpEchoServer.args],
        },
      },
    },
    providers: {
      [provider.providerID]: {
        name: 'LeapMux E2E',
        env: [],
        package: '@opencode/ai/providers/openai-compatible',
        settings: { apiKey: provider.modelKey, baseURL: provider.baseURL },
        models: Object.fromEntries(provider.models.map(model => [
          model.id,
          {
            modelID: model.id,
            name: model.name,
            settings: {},
            capabilities: {
              tools: true,
              input: ['text', 'image', 'pdf'],
              output: ['text'],
            },
            variants: model.reasoning === false
              ? []
              : REASONING_VARIANTS.map(id => ({
                  id,
                  settings: { reasoningEffort: id },
                })),
            // Only the model without reasoning has a price.
            cost: [
              {
                ...(model.reasoning === false
                  ? MOCK_MODEL_PRICE
                  : { input: 0, output: 0 }),
                cache: {},
              },
            ],
            limit: { context: 128_000, output: 16_000 },
          },
        ])),
      },
    },
  }
}
