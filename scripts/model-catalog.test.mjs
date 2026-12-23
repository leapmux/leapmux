import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, describe, expect, it } from 'bun:test'
import { fetchModelCatalog, hasEverySource, joinPortkeyArchive } from './fetch-model-catalog.mjs'
import { generateModelCatalogFiles, serializeCatalog } from './generate-model-catalog.mjs'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'
import { fixtureSources, writeUpstream } from './model-catalog-test-support.mjs'
import { choosePricing, derivePricingCatalog, mergeModelCatalog, otherVersionSpelling, pricingStatistics } from './model-catalog.mjs'
import { buildAjv } from './validate-json.mjs'

const ROOT = resolve(import.meta.dirname, '..')
const SCRATCH = join(ROOT, '.tmp')
const directories = []
const json = path => JSON.parse(readFileSync(path, 'utf8'))
const RULES_PATH = join(ROOT, 'scripts/model-catalog-rules.json')
const RULES = json(RULES_PATH)

function scratch() {
  mkdirSync(SCRATCH, { recursive: true })
  const directory = mkdtempSync(join(SCRATCH, 'model-catalog-'))
  directories.push(directory)
  return directory
}

afterEach(() => {
  for (const directory of directories.splice(0))
    rmSync(directory, { recursive: true, force: true })
})

const METADATA = {
  fetchedAt: '2026-12-23T11:00:00Z',
  digest: 'abcdef0123456789',
  sources: Object.fromEntries(CATALOG_SOURCES.map(({ id }) => [
    id,
    { url: `https://example.com/${id}`, sha256: id },
  ])),
}
function merge({ sources = fixtureSources(), fetchedAt = METADATA.fetchedAt, rules = RULES } = {}) {
  return mergeModelCatalog({
    sources,
    metadata: { ...METADATA, fetchedAt },
    rules,
  })
}
function rates(input, output, more = {}) {
  return {
    usdPerMtok: { input, output, ...more },
  }
}
const ballots = prices => Object.entries(prices).map(([source, pricing]) => ({ source, pricing }))

describe('the vote on a price', () => {
  it.each([
    [
      'one source',
      {
        litellm: rates(4, 20),
      },
      4,
      'single',
      ['litellm'],
    ],
    [
      'every source',
      {
        modelsDev: rates(4, 20),
        litellm: rates(4, 20),
      },
      4,
      'unanimous',
      ['modelsDev', 'litellm'],
    ],
    [
      'more than half against the first source',
      {
        modelsDev: rates(1.5, 7.5),
        litellm: rates(1.5, 9),
        catwalk: rates(1.5, 9),
      },
      1.5,
      'majority',
      ['litellm', 'catwalk'],
    ],
    [
      'the first source of a tie',
      {
        modelsDev: rates(1, 2),
        litellm: rates(3, 4),
      },
      1,
      'tieBreak',
      ['modelsDev'],
    ],
    [
      'the first source when two of four agree',
      {
        modelsDev: rates(1, 2),
        litellm: rates(3, 4),
        catwalk: rates(5, 6),
        portkey: rates(5, 6),
      },
      1,
      'tieBreak',
      ['modelsDev'],
    ],
    [
      'the sources that state a price',
      {
        modelsDev: null,
        litellm: rates(3, 4),
        catwalk: null,
      },
      3,
      'single',
      ['litellm'],
    ],
  ])('lets %s decide', (_, prices, input, basis, from) => {
    expect(choosePricing(ballots(prices))).toMatchObject({
      usdPerMtok: { input },
      basis,
      from,
    })
  })

  it('takes the input and the output rate together, so it never invents a price', () => {
    // Two sources agree on each rate, but no two sources agree on both.
    const { usdPerMtok } = choosePricing(ballots({
      modelsDev: rates(1, 10),
      litellm: rates(1, 20),
      catwalk: rates(2, 20),
    }))
    expect(usdPerMtok).toEqual({ input: 1, output: 10 })
  })

  it('takes the other rates from the sources with the chosen price only', () => {
    const { usdPerMtok } = choosePricing(ballots({
      modelsDev: rates(1, 1, { cacheRead: 0.9, reasoning: 7 }),
      litellm: rates(4, 20, { cacheRead: 0.4 }),
      catwalk: rates(4, 20, { cacheRead: 0.3, cacheWrite: 5 }),
      portkey: rates(4, 20, { cacheRead: 0.3 }),
    }))
    expect(usdPerMtok).toEqual({
      input: 4,
      output: 20,
      cacheRead: 0.3,
      cacheWrite: 5,
    })
  })

  it('lets a verified price win over a unanimous vote', () => {
    const verified = {
      usdPerMtok: { input: 0.75, output: 3.75 },
      source: 'https://example.com/pricing',
    }
    expect(choosePricing(ballots({
      modelsDev: rates(1.5, 7.5),
      catwalk: rates(1.5, 7.5),
    }), verified))
      .toEqual({
        usdPerMtok: { input: 0.75, output: 3.75 },
        basis: 'verified',
        from: ['https://example.com/pricing'],
      })
  })

  it('has no price without a ballot', () => {
    expect(choosePricing([])).toBeUndefined()
    expect(choosePricing(ballots({ modelsDev: null }))).toBeUndefined()
  })
})

describe('the merged catalog', () => {
  it('joins the names of one provider and one model across the sources', () => {
    const { models } = merge()
    // Catwalk writes the ID in another case, and LiteLLM calls the provider "gemini".
    expect(Object.keys(models['anthropic/claude-opus-5-6'].sources)).toEqual([
      'modelsDev',
      'litellm',
      'catwalk',
      'portkey',
      'genaiPrices',
    ])
    expect(Object.keys(models['google/gemini-3.8-flash'].sources)).toEqual(['modelsDev', 'litellm', 'catwalk'])
    expect(models['azure/gpt-5.6-terra'].pricing.basis).toBe('unanimous')
  })

  it('unifies what each source knows', () => {
    expect(merge().models['anthropic/claude-opus-5-6']).toMatchObject({
      provider: 'anthropic',
      id: 'claude-opus-5-6',
      name: 'Claude Opus 5.6',
      canonicalId: 'anthropic/claude-opus-5-6',
      family: 'claude-opus',
      releaseDate: '2026-12-21',
      deprecationDate: '2028-01-01',
      // models.dev comes first, and the other sources fill the gaps.
      limits: { context: 900_000, output: 128_000 },
      maxAttachments: 600,
      capabilities: { toolCall: true, vision: true, audioInput: false },
      reasoning: {
        levels: ['low', 'high'],
        defaultLevel: 'high',
        budgetTokens: { min: 1024 },
      },
      pricing: {
        usdPerMtok: {
          input: 4,
          output: 20,
          cacheRead: 0.2,
          cacheWrite: 5,
          cacheWrite1h: 8,
        },
        basis: 'majority',
        from: [
          'modelsDev',
          'litellm',
          'catwalk',
          'portkey',
        ],
        tiers: [
          {
            aboveInputTokens: 200_000,
            usdPerMtok: { input: 8, output: 30 },
          },
        ],
        modes: {
          fast: { input: 24, output: 120 },
        },
      },
    })
  })

  it('keeps every original record unchanged', () => {
    const sources = fixtureSources()
    const { models, providers } = merge({ sources })
    const kept = models['anthropic/claude-opus-5-6'].sources
    expect(kept.litellm).toEqual([
      { key: 'claude-opus-5-6', record: sources.litellm['claude-opus-5-6'] },
    ])
    expect(kept.genaiPrices[0].record.prices).toHaveLength(3)
    expect(kept.catwalk[0].key).toBe('Claude-Opus-5-6')
    expect(providers.anthropic.sources.portkey[0].record).toEqual(sources.portkey.general.anthropic)
    expect(models['openai/text-embedding-9']).toMatchObject({ mode: 'embedding' })
  })

  it('unifies the providers, without a setting that stands in for an address', () => {
    expect(merge().providers.anthropic).toMatchObject({
      name: 'Anthropic',
      envVars: ['ANTHROPIC_API_KEY'],
      apiType: 'messages',
      defaultSmallModel: 'claude-haiku-5-5',
      pricingUrls: ['https://www.anthropic.com/pricing'],
    })
    expect(merge().providers.anthropic.apiUrl).toBeUndefined()
  })

  it('uses the genai-prices price of the day of the download', () => {
    const only = {
      ...fixtureSources(),
    }
    for (const [date, input] of [
      ['2026-12-20', 9],
      ['2026-12-21', 5],
      ['2027-06-01', 1],
    ]) {
      const { records } = CATALOG_SOURCES.find(({ id }) => id === 'genaiPrices').read(only.genaiPrices, { date })
      expect(records[0].pricing.usdPerMtok.input).toBe(input)
    }
  })

  it('uses a verified price until its last day, and the vote after it', () => {
    const price = fetchedAt => merge({ fetchedAt }).models['google/gemini-3.8-flash'].pricing
    expect(price('2026-12-31T23:59:59Z')).toMatchObject({
      usdPerMtok: { input: 0.75, output: 3.75 },
      basis: 'verified',
    })
    expect(price('2027-01-01T00:00:00Z')).toMatchObject({
      usdPerMtok: { input: 1.5, output: 7.5 },
      basis: 'majority',
    })
  })

  it('gives no price to a model that every source lists as free', () => {
    const model = merge().models['free-host/open-model']
    expect(model.pricing).toBeUndefined()
    expect(model.sources.modelsDev[0].record.cost).toEqual({ input: 0, output: 0 })
  })

  it('gives one vote to a source that lists a model twice', () => {
    const sources = fixtureSources()
    // Both LiteLLM providers are Azure in models.dev.
    sources.litellm['azure/gpt-5.6-terra'] = {
      litellm_provider: 'azure',
      mode: 'chat',
      input_cost_per_token: 9e-6,
      output_cost_per_token: 9e-6,
    }
    const model = merge({ sources }).models['azure/gpt-5.6-terra']
    expect(model.sources.litellm).toHaveLength(2)
    expect(model.pricing.from).toEqual(['modelsDev', 'litellm'])
  })

  it('refuses a source without data', () => {
    expect(() => merge({
      sources: {
        ...fixtureSources(),
        catwalk: undefined,
      },
    })).toThrow('catwalk')
    expect(() => merge({
      sources: {
        ...fixtureSources(),
        catwalk: [],
      },
    })).toThrow('Catwalk contains no model')
  })

  it('counts how the prices were chosen', () => {
    expect(pricingStatistics(merge())).toEqual({
      models: 8,
      priced: 6,
      single: 2,
      unanimous: 1,
      majority: 1,
      tieBreak: 0,
      verified: 2,
    })
  })
})

describe('the embedded pricing catalog', () => {
  it('lists a model under its provider, its LiteLLM keys, and the ID that the vendor uses', () => {
    const { pricing } = derivePricingCatalog(merge(), RULES)
    const opus = {
      inputUsdPerMtokMicros: 4_000_000,
      cacheReadUsdPerMtokMicros: 200_000,
      cacheWriteUsdPerMtokMicros: 5_000_000,
      outputUsdPerMtokMicros: 20_000_000,
      reasoningUsdPerMtokMicros: 20_000_000,
    }
    expect(pricing.models['anthropic/claude-opus-5-6']).toEqual(opus)
    expect(pricing.models['claude-opus-5-6']).toEqual(opus)
    expect(pricing.models['azure_ai/gpt-5.6-terra']).toEqual(pricing.models['azure/gpt-5.6-terra'])
    // Azure sells the model of another vendor, so the ID alone has no price here.
    expect(pricing.models['gpt-5.6-terra']).toBeUndefined()
  })

  it('prefers the vendor to a reseller for the ID alone', () => {
    // LiteLLM uses the bare key for Vertex AI.
    const rules = { ...RULES, verifiedPrices: [] }
    const { pricing } = derivePricingCatalog(merge({ rules }), rules)
    expect(pricing.models['google-vertex/gemini-3.8-flash'].inputUsdPerMtokMicros).toBe(900_000)
    expect(pricing.models['gemini-3.8-flash'].inputUsdPerMtokMicros).toBe(1_500_000)
  })

  it('uses the input and the output rate for a rate that no source states', () => {
    const { pricing } = derivePricingCatalog(merge(), RULES)
    expect(pricing.models['claude-opus-4-6']).toEqual({
      inputUsdPerMtokMicros: 5_000_000,
      cacheReadUsdPerMtokMicros: 5_000_000,
      cacheWriteUsdPerMtokMicros: 5_000_000,
      outputUsdPerMtokMicros: 25_000_000,
      reasoningUsdPerMtokMicros: 25_000_000,
    })
  })

  it('points a family name at the newest released model', () => {
    const { pricing } = derivePricingCatalog(merge(), RULES)
    expect(pricing.aliases.opus).toBe('claude-opus-5-6')
  })

  it('adds the other spelling of a version', () => {
    expect(derivePricingCatalog(merge(), RULES).pricing.aliases).toMatchObject({ 'claude-opus-5.6': 'claude-opus-5-6', 'gemini-3-8-flash': 'gemini-3.8-flash' })
  })

  it('leaves out an alias whose target has no price, and reports it', () => {
    const { pricing, skippedAliases } = derivePricingCatalog(merge(), RULES)
    expect(skippedAliases).toContain('deepseek-r1')
    expect(skippedAliases).toContain('haiku')
    expect(pricing.aliases['deepseek-r1']).toBeUndefined()
  })
})

describe('the other spelling of a version', () => {
  it.each([
    ['claude-opus-4-6', 'claude-opus-4.6'],
    ['claude-opus-4.6', 'claude-opus-4-6'],
    ['claude-3-5-haiku', 'claude-3.5-haiku'],
    ['claude-opus-4-5-20251101', undefined],
    ['gpt-5.6-terra', 'gpt-5-6-terra'],
    ['gpt-5', undefined],
    ['claude-opus-4-20250514', undefined],
    ['gpt-4o-2024-05-13', undefined],
    ['gpt-4-0613', undefined],
    ['model-1.2.3', undefined],
  ])('changes %s to %s', (id, other) => {
    expect(otherVersionSpelling(id)).toBe(other)
  })
})

describe('the committed rules', () => {
  it('list every source once in the tie-break order', () => {
    expect([...RULES.tieBreakOrder].sort()).toEqual(CATALOG_SOURCES.map(({ id }) => id).sort())
  })

  it('give each verified price an end that its check precedes', () => {
    for (const { until, checkedAt } of RULES.verifiedPrices)
      expect(until === undefined || until >= checkedAt).toBe(true)
  })
})

describe('the scripts', () => {
  it('fetch and generate files that match their schemas, and the same bytes for the same input', async () => {
    const root = scratch()
    const outDir = join(root, 'cache')
    const now = () => new Date('2026-12-23T11:00:00.123Z')
    const fetched = await fetchModelCatalog({
      outDir,
      baseUrl: writeUpstream(join(root, 'upstream')),
      now,
    })
    expect(fetched.map(({ name }) => name)).toEqual(CATALOG_SOURCES.map(({ name }) => name))
    const generate = name => generateModelCatalogFiles({
      sources: outDir,
      rules: RULES_PATH,
      catalog: join(root, name, 'catalog.json'),
      pricing: join(root, name, 'pricing.json'),
    })
    const { version } = generate('a')
    generate('b')
    expect(version).toMatch(/^2026-12-23-[0-9a-f]{12}$/)
    for (const [file, schema] of [
      ['catalog.json', 'scripts/model-catalog.schema.json'],
      ['pricing.json', 'backend/internal/worker/usage/pricing_catalog.schema.json'],
    ]) {
      expect(readFileSync(join(root, 'a', file), 'utf8')).toBe(readFileSync(join(root, 'b', file), 'utf8'))
      const validate = buildAjv().compile(json(join(ROOT, schema)))
      expect(validate(json(join(root, 'a', file))) || validate.errors).toBe(true)
    }
  })

  it('reports every source that failed, and writes nothing', async () => {
    const root = scratch()
    const upstream = join(root, 'upstream')
    const baseUrl = writeUpstream(upstream)
    writeFileSync(join(upstream, 'catwalk.json'), '<html>Bad gateway</html>')
    writeFileSync(join(upstream, 'litellm.json'), '{}')
    rmSync(join(upstream, 'portkey.json'))
    const outDir = join(root, 'cache')
    const error = await fetchModelCatalog({ outDir, baseUrl }).catch(reason => reason)
    expect(error.message).toContain('LiteLLM: the file contains no model with a price')
    expect(error.message).toContain('Catwalk: ')
    expect(error.message).toContain('Portkey Models: ')
    expect(error.message).not.toContain('models.dev')
    expect(() => readFileSync(join(outDir, 'metadata.json'))).toThrow()
  })

  it('tell a complete cache from an incomplete one', async () => {
    const root = scratch()
    const outDir = join(root, 'cache')
    expect(hasEverySource(outDir)).toBe(false)
    await fetchModelCatalog({
      outDir,
      baseUrl: writeUpstream(join(root, 'upstream')),
    })
    expect(hasEverySource(outDir)).toBe(true)
    writeFileSync(join(outDir, 'portkey.json'), '')
    expect(hasEverySource(outDir)).toBe(false)
  })

  it('joins the files of the Portkey archive', async () => {
    const archive = await new Bun.Archive({
      'models-main/pricing/openai.json': '{"gpt-9":{"pricing_config":{}}}',
      'models-main/general/openai.json': '{"name":"openai"}',
      'models-main/scripts/pricing/other.json': '{"ignored":true}',
      'models-main/package.json': '{"ignored":true}',
    }, { compress: 'gzip' }).bytes()
    expect(JSON.parse(await joinPortkeyArchive(archive))).toEqual({
      general: {
        openai: { name: 'openai' },
      },
      pricing: {
        openai: {
          'gpt-9': { pricing_config: {} },
        },
      },
    })
  })

  it('writes each model on its own line', () => {
    expect(serializeCatalog({
      version: '1',
      models: {
        a: { b: 1 },
        c: {},
      },
      aliases: {},
    })).toBe('{\n  "version": "1",\n  "models": {\n    "a": {"b":1},\n    "c": {}\n  },\n  "aliases": {}\n}\n')
  })
})
