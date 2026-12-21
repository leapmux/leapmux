import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it } from 'bun:test'
import { fetchPricingCatalog, validateUpstreamPricingPayload } from './fetch-pricing-catalog.mjs'
import {
  generatePricingCatalogFile,
  mergePricingCatalog,
  parseLitellmEntry,
  toUsdPerMtokMicros,
  validateCatalogObject,
} from './generate-pricing-catalog.mjs'
import { buildAjv, validateAgainstSchema } from './validate-json.mjs'

const ROOT = resolve(import.meta.dirname, '..')
const SCRATCH_ROOT = join(ROOT, '.tmp')
const scratchDirs = []

function scratchDir(prefix) {
  mkdirSync(SCRATCH_ROOT, { recursive: true })
  const dir = mkdtempSync(join(SCRATCH_ROOT, prefix))
  scratchDirs.push(dir)
  return dir
}

afterEach(() => {
  for (const dir of scratchDirs.splice(0))
    rmSync(dir, { recursive: true, force: true })
})

const SAMPLE_BASELINE = {
  version: '2026-12-21',
  source: 'litellm-snapshot',
  updatedAt: '2026-12-21T00:00:00Z',
  models: {
    'claude-opus-4-6': {
      inputUsdPerMtokMicros: 15_000_000,
      cacheReadUsdPerMtokMicros: 1_500_000,
      cacheWriteUsdPerMtokMicros: 18_750_000,
      outputUsdPerMtokMicros: 75_000_000,
      reasoningUsdPerMtokMicros: 75_000_000,
    },
    'gpt-5.4-codex': {
      inputUsdPerMtokMicros: 2_500_000,
      cacheReadUsdPerMtokMicros: 250_000,
      cacheWriteUsdPerMtokMicros: 2_500_000,
      outputUsdPerMtokMicros: 15_000_000,
      reasoningUsdPerMtokMicros: 15_000_000,
    },
  },
  aliases: {
    opus: 'claude-opus-4-6',
  },
}

describe('pricing catalog conversion and merge', () => {
  it('converts per-token USD rates to integer micro-USD per 1M tokens and rejects invalid inputs', () => {
    expect(toUsdPerMtokMicros(0.000005)).toBe(5_000_000)
    expect(toUsdPerMtokMicros(5e-7)).toBe(500_000)
    expect(toUsdPerMtokMicros(0.00000625)).toBe(6_250_000)
    expect(toUsdPerMtokMicros(0)).toBe(0)
    expect(toUsdPerMtokMicros(-0.000001)).toBeNull()
    expect(toUsdPerMtokMicros(Number.NaN)).toBeNull()
    expect(toUsdPerMtokMicros(Number.POSITIVE_INFINITY)).toBeNull()
    expect(toUsdPerMtokMicros('0.000005')).toBeNull()
  })

  it('filters LiteLLM entries to priced chat, responses, and completion models with clean fallbacks', () => {
    expect(parseLitellmEntry({
      mode: 'chat',
      input_cost_per_token: 0.000005,
      cache_read_input_token_cost: 5e-7,
      cache_creation_input_token_cost: 0.00000625,
      output_cost_per_token: 0.000025,
    })).toEqual({
      inputUsdPerMtokMicros: 5_000_000,
      cacheReadUsdPerMtokMicros: 500_000,
      cacheWriteUsdPerMtokMicros: 6_250_000,
      outputUsdPerMtokMicros: 25_000_000,
      reasoningUsdPerMtokMicros: 25_000_000,
    })

    // Missing cache/reasoning fields fall back to input/output rates.
    expect(parseLitellmEntry({
      mode: 'responses',
      input_cost_per_token: 0.000002,
      output_cost_per_token: 0.000008,
    })).toEqual({
      inputUsdPerMtokMicros: 2_000_000,
      cacheReadUsdPerMtokMicros: 2_000_000,
      cacheWriteUsdPerMtokMicros: 2_000_000,
      outputUsdPerMtokMicros: 8_000_000,
      reasoningUsdPerMtokMicros: 8_000_000,
    })

    // Non-LLM modes and zero-priced placeholders are excluded.
    expect(parseLitellmEntry({ mode: 'image_generation', input_cost_per_token: 0.001, output_cost_per_token: 0.002 })).toBeNull()
    expect(parseLitellmEntry({ mode: 'embedding', input_cost_per_token: 0.0000001, output_cost_per_token: 0 })).toBeNull()
    expect(parseLitellmEntry({ mode: 'chat', input_cost_per_token: 0, output_cost_per_token: 0 })).toBeNull()
    expect(parseLitellmEntry({ mode: 'chat', input_cost_per_token: -1, output_cost_per_token: 1 })).toBeNull()
  })

  it('overlays upstream updates onto baseline while preserving baseline-only models and curated aliases', () => {
    const upstream = {
      'sample_spec': { mode: 'one of: chat, embedding' },
      'Claude-Opus-4-6': {
        mode: 'chat',
        input_cost_per_token: 0.000005,
        cache_read_input_token_cost: 5e-7,
        cache_creation_input_token_cost: 0.00000625,
        output_cost_per_token: 0.000025,
      },
      'xai/grok-code-fast-1': {
        mode: 'chat',
        input_cost_per_token: 0.000001,
        cache_read_input_token_cost: 2e-7,
        output_cost_per_token: 0.000002,
        output_cost_per_reasoning_token: 0.000003,
      },
      'bad key with space': {
        mode: 'chat',
        input_cost_per_token: 0.000001,
        output_cost_per_token: 0.000002,
      },
    }

    const { catalog, upstreamAccepted } = mergePricingCatalog({
      upstream,
      metadata: { fetchedAt: '2026-12-22T03:04:05Z' },
      baseline: SAMPLE_BASELINE,
      upstreamHash: 'abcdef1234567890',
    })

    expect(upstreamAccepted).toBe(2)
    expect(catalog.version).toBe('2026-12-22-litellm-abcdef123456')
    expect(catalog.source).toBe('litellm+baseline')
    expect(catalog.updatedAt).toBe('2026-12-22T03:04:05Z')
    // Upstream updated claude-opus-4-6.
    expect(catalog.models['claude-opus-4-6'].inputUsdPerMtokMicros).toBe(5_000_000)
    expect(catalog.models['claude-opus-4-6'].outputUsdPerMtokMicros).toBe(25_000_000)
    // Baseline-only gpt-5.4-codex preserved.
    expect(catalog.models['gpt-5.4-codex']).toEqual(SAMPLE_BASELINE.models['gpt-5.4-codex'])
    // New upstream model included with explicit reasoning rate.
    expect(catalog.models['xai/grok-code-fast-1'].reasoningUsdPerMtokMicros).toBe(3_000_000)
    // Curated aliases preserved.
    expect(catalog.aliases).toEqual({ opus: 'claude-opus-4-6' })
    // Keys are deterministically sorted.
    expect(Object.keys(catalog.models)).toEqual([
      'claude-opus-4-6',
      'gpt-5.4-codex',
      'xai/grok-code-fast-1',
    ])
  })

  it('produces schema-valid deterministic JSON when fetched and generated end-to-end', async () => {
    const dir = scratchDir('pricing-e2e-')
    const upstreamSrc = join(dir, 'remote-litellm.json')
    writeFileSync(upstreamSrc, JSON.stringify({
      'claude-sonnet-4-6': {
        mode: 'chat',
        input_cost_per_token: 0.000003,
        cache_read_input_token_cost: 3e-7,
        cache_creation_input_token_cost: 0.00000375,
        output_cost_per_token: 0.000015,
      },
      'gpt-5.3-codex': {
        mode: 'responses',
        input_cost_per_token: 0.00000175,
        cache_read_input_token_cost: 1.75e-7,
        output_cost_per_token: 0.000014,
      },
    }))

    const cacheDir = join(dir, 'cache')
    const fetched = await fetchPricingCatalog({
      outDir: cacheDir,
      url: pathToFileURL(upstreamSrc).href,
      now: () => new Date('2026-12-22T12:00:00.000Z'),
    })
    expect(fetched.validEntries).toBe(2)

    const outA = join(dir, 'out-a', 'pricing_catalog.json')
    const outB = join(dir, 'out-b', 'pricing_catalog.json')
    const baselinePath = join(ROOT, 'backend/internal/worker/usage/pricing_catalog_baseline.json')
    const schemaPath = join(ROOT, 'backend/internal/worker/usage/pricing_catalog.schema.json')

    generatePricingCatalogFile({
      upstreamPath: join(cacheDir, 'litellm_model_prices.json'),
      metadataPath: join(cacheDir, 'metadata.json'),
      baselinePath,
      outPath: outA,
    })
    generatePricingCatalogFile({
      upstreamPath: join(cacheDir, 'litellm_model_prices.json'),
      metadataPath: join(cacheDir, 'metadata.json'),
      baselinePath,
      outPath: outB,
    })

    // Deterministic output for identical inputs.
    expect(readFileSync(outA, 'utf8')).toBe(readFileSync(outB, 'utf8'))

    // Conforms strictly to pricing_catalog.schema.json.
    const failure = validateAgainstSchema(buildAjv(), new Map(), outA, schemaPath)
    expect(failure).toBeNull()
  })

  it('rejects malformed or empty upstream payloads before caching', () => {
    expect(() => validateUpstreamPricingPayload('<html>503</html>')).toThrow('not valid JSON')
    expect(() => validateUpstreamPricingPayload('[]')).toThrow('must be a JSON object')
    expect(() => validateUpstreamPricingPayload('{}')).toThrow('no valid priced model entries')
    expect(() => validateCatalogObject({ ...SAMPLE_BASELINE, updatedAt: 'not-a-date' })).toThrow('updatedAt')
  })
})
