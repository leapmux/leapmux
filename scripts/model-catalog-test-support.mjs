// Fixtures of the model catalog tests: small upstream files that hold the cases of the real ones.

import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'

/** One small file for each source, in the format of the source. */
export function fixtureSources() {
  return {
    litellm: {
      'sample_spec': {
        litellm_provider: 'openai',
        mode: 'chat',
        input_cost_per_token: 1,
        output_cost_per_token: 1,
      },
      'claude-opus-5-6': {
        litellm_provider: 'anthropic',
        mode: 'chat',
        input_cost_per_token: 4e-6,
        output_cost_per_token: 2e-5,
        cache_read_input_token_cost: 2e-7,
        cache_creation_input_token_cost: 5e-6,
        cache_creation_input_token_cost_above_1hr: 8e-6,
        input_cost_per_token_above_200k_tokens: 8e-6,
        input_cost_per_token_batches: 2e-6,
        input_cost_per_token_above_200k_tokens_priority: 1.6e-5,
        max_input_tokens: 1_000_000,
        max_output_tokens: 128_000,
        supports_vision: true,
        deprecation_date: '2028-01-01',
        an_unknown_field: 'kept',
      },
      'gemini/gemini-3.8-flash': {
        litellm_provider: 'gemini',
        mode: 'chat',
        input_cost_per_token: 7.5e-7,
        output_cost_per_token: 3.75e-6,
      },
      'gemini-3.8-flash': {
        litellm_provider: 'vertex_ai-language-models',
        mode: 'chat',
        input_cost_per_token: 9e-7,
        output_cost_per_token: 9e-6,
      },
      'azure_ai/gpt-5.6-terra': {
        litellm_provider: 'azure_ai',
        mode: 'chat',
        input_cost_per_token: 2e-6,
        output_cost_per_token: 1.2e-5,
      },
      'text-embedding-9': { litellm_provider: 'openai', mode: 'embedding' },
    },
    modelsDev: {
      'anthropic': {
        id: 'anthropic',
        name: 'Anthropic',
        env: ['ANTHROPIC_API_KEY'],
        npm: '@ai-sdk/anthropic',
        doc: 'https://docs.anthropic.com',
        models: {
          'claude-opus-5-6': {
            id: 'claude-opus-5-6',
            name: 'Claude Opus 5.6',
            family: 'claude-opus',
            canonical_model_id: 'anthropic/claude-opus-5-6',
            release_date: '2026-12-21',
            knowledge: '2026-10',
            tool_call: true,
            reasoning: true,
            open_weights: false,
            reasoning_options: [
              {
                type: 'effort',
                values: ['low', 'high'],
              },
              { type: 'budget_tokens', min: 1024 },
            ],
            limit: { context: 900_000, output: 128_000 },
            modalities: {
              input: ['text', 'image'],
              output: ['text'],
            },
            cost: {
              input: 4,
              output: 20,
              cache_read: 0.2,
              tiers: [
                {
                  tier: { type: 'context', size: 200_000 },
                  input: 8,
                  output: 30,
                },
              ],
            },
            experimental: {
              modes: {
                fast: {
                  cost: { input: 24, output: 120 },
                },
              },
            },
          },
          'claude-opus-4-6': {
            id: 'claude-opus-4-6',
            name: 'Claude Opus 4.6',
            family: 'claude-opus',
            release_date: '2026-02-04',
            cost: { input: 5, output: 25 },
          },
          'claude-opus-9': {
            id: 'claude-opus-9',
            name: 'Claude Opus 9',
            family: 'claude-opus',
            release_date: '2027-01-01',
            status: 'alpha',
            cost: { input: 1, output: 1 },
          },
        },
      },
      'google': {
        id: 'google',
        name: 'Google',
        models: {
          'gemini-3.8-flash': {
            id: 'gemini-3.8-flash',
            name: 'Gemini 3.8 Flash',
            cost: { input: 1.5, output: 7.5, cache_read: 0.15 },
          },
        },
      },
      'azure': {
        id: 'azure',
        name: 'Azure',
        models: {
          'gpt-5.6-terra': {
            id: 'gpt-5.6-terra',
            name: 'GPT-5.6 Terra',
            cost: { input: 2, output: 12 },
          },
        },
      },
      'free-host': {
        id: 'free-host',
        name: 'Free Host',
        models: {
          'open-model': {
            id: 'open-model',
            name: 'Open Model',
            cost: { input: 0, output: 0 },
          },
        },
      },
    },
    catwalk: [
      {
        id: 'anthropic',
        name: 'Anthropic',
        type: 'messages',
        api_key: '$ANTHROPIC_API_KEY',
        api_endpoint: '$ANTHROPIC_API_ENDPOINT',
        default_large_model_id: 'claude-opus-5-6',
        default_small_model_id: 'claude-haiku-5-5',
        models: [
          {
            id: 'Claude-Opus-5-6',
            name: 'Claude Opus 5.6',
            context_window: 1_000_000,
            default_max_tokens: 128_000,
            max_attachments: 600,
            capabilities: { vision: true, audio: false },
            reasoning: {
              thinking: 'toggleable',
              default_effort_level: 'high',
              effort_levels: [
                { value: 'low', display: 'Low' },
              ],
            },
            pricing: { input: 4, output: 20, cache_hit: 0.3 },
          },
        ],
      },
      {
        id: 'gemini',
        name: 'Google Gemini',
        type: 'google',
        models: [
          {
            id: 'gemini-3.8-flash',
            name: 'Gemini 3.8 Flash',
            pricing: { input: 1.5, output: 7.5 },
          },
        ],
      },
    ],
    genaiPrices: [
      {
        id: 'anthropic',
        name: 'Anthropic',
        pricing_urls: ['https://www.anthropic.com/pricing'],
        models: [
          {
            id: 'claude-opus-5-6',
            match: { equals: 'claude-opus-5-6' },
            prices: [
              {
                prices: { input_mtok: 9, output_mtok: 90 },
              },
              {
                constraint: { start_date: '2026-12-21' },
                prices: {
                  input_mtok: {
                    base: 5,
                    tiers: [
                      { start: 200_000, price: 10 },
                    ],
                  },
                  output_mtok: 25,
                },
              },
              {
                constraint: { start_date: '2027-06-01' },
                prices: { input_mtok: 1, output_mtok: 1 },
              },
            ],
          },
        ],
      },
    ],
    portkey: {
      general: {
        anthropic: {
          name: 'anthropic',
          default: {
            params: [
              { key: 'max_tokens' },
            ],
          },
        },
      },
      pricing: {
        anthropic: {
          'default': {
            pricing_config: {
              pay_as_you_go: {
                request_token: { price: 1 },
                response_token: { price: 1 },
              },
            },
          },
          'claude-opus-5-6': {
            pricing_config: {
              pay_as_you_go: {
                request_token: { price: 0.0004 },
                response_token: { price: 0.002 },
                additional_units: {
                  cache_write_1h: { price: 0.0008 },
                },
              },
              batch_config: {
                request_token: { price: 0.0002 },
                response_token: { price: 0.001 },
              },
            },
          },
        },
      },
    },
  }
}

/** Write one file for each source, and return the URL of the directory for MODEL_CATALOG_BASE_URL. */
export function writeUpstream(directory, sources = fixtureSources()) {
  mkdirSync(directory, { recursive: true })
  for (const { id, file } of CATALOG_SOURCES)
    writeFileSync(join(directory, file), JSON.stringify(sources[id]))
  return pathToFileURL(directory).href
}
