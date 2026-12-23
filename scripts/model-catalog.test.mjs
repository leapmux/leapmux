import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { pathToFileURL } from 'node:url'
import { afterEach, describe, expect, it } from 'bun:test'
import { fetchModelCatalog, hasEverySource, joinPortkeyArchive } from './fetch-model-catalog.mjs'
import { generateModelCatalog, readCatalog } from './generate-model-catalog.mjs'
import { choosePricing, priceOn, pricePeriods } from './model-catalog-prices.mjs'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'
import { fixtureSources, writeUpstream } from './model-catalog-test-support.mjs'
import { mergeModelCatalog, pricingStatistics, withoutRecords } from './model-catalog.mjs'
import { PUBLISHED_CATALOG_URL, publishModelCatalog } from './publish-model-catalog.mjs'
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
function merge({ sources = fixtureSources(), fetchedAt = METADATA.fetchedAt, rules = RULES, previous } = {}) {
  return mergeModelCatalog({
    sources,
    metadata: { ...METADATA, fetchedAt },
    rules,
    previous,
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
  ])('lets %s decide', (_, prices, input, basis, sources) => {
    expect(choosePricing(ballots(prices))).toMatchObject({
      usdPerMtok: { input },
      basis,
      sources,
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
        sources: ['https://example.com/pricing'],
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
    expect(models['azure/gpt-5.6-terra'].prices[0].basis).toBe('unanimous')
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
      prices: [
        {
          usdPerMtok: {
            input: 4,
            output: 20,
            cacheRead: 0.2,
            cacheWrite: 5,
            cacheWrite1h: 8,
          },
          basis: 'majority',
          sources: [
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
      ],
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
    const { prices } = merge().models['google/gemini-3.8-flash']
    expect(priceOn(prices, '2026-12-31')).toMatchObject({
      usdPerMtok: { input: 0.75, output: 3.75 },
      basis: 'verified',
    })
    expect(priceOn(prices, '2027-01-01')).toMatchObject({
      from: '2027-01-01',
      usdPerMtok: { input: 1.5, output: 7.5 },
      basis: 'majority',
    })
  })

  it('gives no price to a model that every source lists as free', () => {
    const model = merge().models['free-host/open-model']
    expect(model.prices).toBeUndefined()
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
    expect(model.prices[0].sources).toEqual(['modelsDev', 'litellm'])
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

  it('lists the vendors in the order of the rules', () => {
    expect(merge().vendors).toEqual(RULES.firstPartyProviders)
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

describe('the prices over time', () => {
  const voted = (input, output = 10, more = {}) => ({
    ...rates(input, output, more),
    basis: 'majority',
    sources: ['modelsDev'],
  })
  const verified = (input, limits) => ({
    usdPerMtok: { input, output: 10 },
    source: 'https://example.com/pricing',
    ...limits,
  })
  /** The start and the input rate of each period. */
  const outline = periods => periods.map(({ from, usdPerMtok }) => [from, usdPerMtok.input])

  it('has one period without a start on the first day', () => {
    expect(pricePeriods({
      voted: voted(1),
      today: '2026-12-23',
    })).toEqual([
      voted(1),
    ])
  })

  it('has no period without a price', () => {
    expect(pricePeriods({ voted: undefined, today: '2026-12-23' })).toEqual([])
  })

  it('starts a period on the day of a change only', () => {
    let history
    const days = [
      ['2026-12-23', 1],
      ['2026-12-24', 1],
      ['2026-12-25', 2],
      ['2026-12-26', 2],
      ['2026-12-27', 1],
    ]
    for (const [today, input] of days) {
      history = pricePeriods({
        voted: voted(input),
        history,
        today,
      })
    }
    expect(outline(history)).toEqual([
      [undefined, 1],
      ['2026-12-25', 2],
      ['2026-12-27', 1],
    ])
  })

  it('replaces the period of an earlier run on the same day', () => {
    const history = [
      voted(1),
      {
        from: '2026-12-25',
        ...voted(9),
      },
    ]
    expect(outline(pricePeriods({
      voted: voted(2),
      history,
      today: '2026-12-25',
    }))).toEqual([
      [undefined, 1],
      ['2026-12-25', 2],
    ])
    expect(outline(pricePeriods({
      voted: voted(1),
      history,
      today: '2026-12-25',
    }))).toEqual([
      [undefined, 1],
    ])
  })

  it('takes a new rate of a known price without a new period', () => {
    const periods = pricePeriods({
      voted: voted(1, 10, { cacheRead: 0.1 }),
      history: [
        voted(1),
      ],
      today: '2026-12-25',
    })
    expect(periods).toEqual([
      voted(1, 10, { cacheRead: 0.1 }),
    ])
  })

  it('keeps the last price of a model that no source prices today', () => {
    expect(outline(pricePeriods({
      voted: undefined,
      history: [
        voted(1),
      ],
      today: '2026-12-25',
    }))).toEqual([
      [undefined, 1],
    ])
  })

  it('starts the history of a model at its first price', () => {
    // A model can be listed before it has a price.
    expect(outline(pricePeriods({
      voted: voted(3),
      history: [],
      today: '2026-12-25',
    }))).toEqual([
      [undefined, 3],
    ])
  })

  it.each([
    [
      'before its last day',
      { until: '2026-12-31' },
      [
        [undefined, 5],
        ['2027-01-01', 1],
      ],
    ],
    [
      'from its first day',
      { from: '2027-01-01' },
      [
        [undefined, 1],
        ['2027-01-01', 5],
      ],
    ],
    [
      'between both days',
      { from: '2026-12-30', until: '2027-02-28' },
      [
        [undefined, 1],
        ['2026-12-30', 5],
        ['2027-03-01', 1],
      ],
    ],
    [
      'on every day',
      {},
      [
        [undefined, 5],
      ],
    ],
  ])('uses a verified price %s', (_, limits, expected) => {
    const input = {
      voted: voted(1),
      verified: [
        verified(5, limits),
      ],
      today: '2026-12-23',
    }
    const periods = pricePeriods(input)
    expect(outline(periods)).toEqual(expected)
    // The next run states the same prices, also when the announced day is in its history.
    expect(outline(pricePeriods({ ...input, history: periods, today: '2026-12-24' }))).toEqual(expected)
  })

  it('keeps the start of the vote after a verified price ended', () => {
    const entry = verified(5, { until: '2026-12-31' })
    let history
    for (const today of [
      '2026-12-23',
      '2026-12-31',
      '2027-01-01',
      '2027-01-05',
    ]) {
      history = pricePeriods({
        voted: voted(1),
        history,
        verified: [entry],
        today,
      })
    }
    expect(outline(history)).toEqual([
      [undefined, 5],
      ['2027-01-01', 1],
    ])
  })

  it('gives the price of a day', () => {
    const periods = [
      {
        from: '2026-12-25',
        ...voted(1),
      },
      {
        from: '2027-01-01',
        ...voted(2),
      },
    ]
    expect(priceOn(periods, '2026-12-24')).toBeUndefined()
    expect(priceOn(periods, '2026-12-25').usdPerMtok.input).toBe(1)
    expect(priceOn(periods, '2026-12-31').usdPerMtok.input).toBe(1)
    expect(priceOn(periods, '2027-01-01').usdPerMtok.input).toBe(2)
    expect(priceOn(undefined, '2027-01-01')).toBeUndefined()
  })
})

describe('the catalog of the next day', () => {
  const next = (sources, previous = withoutRecords(merge())) => merge({ sources, fetchedAt: '2026-12-24T11:00:00Z', previous })

  it('keeps the price of the days before a change', () => {
    const sources = fixtureSources()
    sources.modelsDev.azure.models['gpt-5.6-terra'].cost = { input: 1, output: 6 }
    sources.litellm['azure_ai/gpt-5.6-terra'].input_cost_per_token = 1e-6
    sources.litellm['azure_ai/gpt-5.6-terra'].output_cost_per_token = 6e-6
    const { prices } = next(sources).models['azure/gpt-5.6-terra']
    expect(prices.map(({ from, usdPerMtok }) => [from, usdPerMtok.input])).toEqual([
      [undefined, 2],
      ['2026-12-24', 1],
    ])
  })

  it('keeps a model and its names after every source dropped it', () => {
    const sources = fixtureSources()
    delete sources.modelsDev.azure
    delete sources.litellm['azure_ai/gpt-5.6-terra']
    const { models, names } = next(sources)
    expect(models['azure/gpt-5.6-terra']).toEqual(withoutRecords(merge()).models['azure/gpt-5.6-terra'])
    expect(names['azure_ai/gpt-5.6-terra']).toBe('azure/gpt-5.6-terra')
  })

  it('changes nothing else when the sources did not change', () => {
    const previous = withoutRecords(merge())
    const { version: _version, updatedAt: _updatedAt, ...rest } = withoutRecords(next(fixtureSources(), previous))
    expect(previous).toMatchObject(rest)
  })
})

describe('the names of the models', () => {
  it('list a model under its LiteLLM keys and the ID that the vendor uses', () => {
    const { names } = merge()
    expect(names['claude-opus-5-6']).toBe('anthropic/claude-opus-5-6')
    expect(names['gemini/gemini-3.8-flash']).toBe('google/gemini-3.8-flash')
    expect(names['azure_ai/gpt-5.6-terra']).toBe('azure/gpt-5.6-terra')
    // Azure sells the model of another vendor, so the ID alone has no model here.
    expect(names['gpt-5.6-terra']).toBeUndefined()
  })

  it('prefer the vendor to a reseller for the ID alone', () => {
    // LiteLLM uses the bare key for Vertex AI.
    expect(merge().names['gemini-3.8-flash']).toBe('google/gemini-3.8-flash')
  })

  it('point a family at its newest released model', () => {
    expect(merge().names.opus).toBe('anthropic/claude-opus-5-6')
  })

  it('leave out a name of the rules whose model no source lists', () => {
    const { names } = merge()
    expect(names['deepseek-r1']).toBeUndefined()
    expect(names.haiku).toBeUndefined()
  })

  it('never hide a model, and always have one', () => {
    const { names, models } = merge()
    for (const [name, key] of Object.entries(names)) {
      expect(models[name]).toBeUndefined()
      expect(models[key]).toBeDefined()
    }
  })
})

describe('the committed rules', () => {
  it('list every source once in the tie-break order', () => {
    expect([...RULES.tieBreakOrder].sort()).toEqual(CATALOG_SOURCES.map(({ id }) => id).sort())
  })

  it('give each verified price an end that its check precedes', () => {
    for (const { from, until, checkedAt } of RULES.verifiedPrices)
      expect(until === undefined || (until >= checkedAt && (from === undefined || from <= until))).toBe(true)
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
    const generate = name => generateModelCatalog({
      sources: outDir,
      rules: RULES_PATH,
      out: join(root, name, 'catalog.json.gz'),
      full: join(root, name, 'full.json.gz'),
    })
    const { version } = generate('a')
    generate('b')
    expect(version).toMatch(/^2026-12-23-[0-9a-f]{12}$/)
    const validate = buildAjv().compile(json(join(ROOT, 'scripts/model-catalog.schema.json')))
    for (const file of ['catalog.json.gz', 'full.json.gz']) {
      const bytes = readFileSync(join(root, 'a', file))
      expect(bytes.equals(readFileSync(join(root, 'b', file)))).toBe(true)
      expect(validate(readCatalog(bytes)) || validate.errors).toBe(true)
    }
    const read = file => readCatalog(readFileSync(join(root, 'a', file)))
    expect(read('full.json.gz').models['anthropic/claude-opus-5-6'].sources.catwalk).toHaveLength(1)
    expect(read('catalog.json.gz')).toEqual(withoutRecords(read('full.json.gz')))
    expect(read('catalog.json.gz').models['anthropic/claude-opus-5-6'].sources).toBeUndefined()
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
})

describe('the published catalog', () => {
  const CATALOG = 'model-catalog.json.gz'
  const FULL = 'model-catalog-full.json.gz'

  /** Publish one day after the other. Each day reads the files of the day before, as the site serves them. */
  function site() {
    const root = scratch()
    const warnings = []
    const sourcesUrl = writeUpstream(join(root, 'upstream'))
    return {
      root,
      warnings,
      upstream: join(root, 'upstream'),
      publish: (day, last) => publishModelCatalog({
        outDir: join(root, day),
        publishedUrl: pathToFileURL(join(root, last)).href,
        sourcesUrl,
        now: () => new Date(`${day}T06:00:00Z`),
        warn: message => warnings.push(message),
      }),
      read: (day, file = CATALOG) => readCatalog(readFileSync(join(root, day, file))),
      bytes: (day, file) => readFileSync(join(root, day, file)),
    }
  }

  it('starts a history when the site has no catalog', async () => {
    const { publish, read, warnings } = site()
    expect(await publish('2026-12-23', 'nothing')).toContain('8 models, 6 with a price')
    expect(warnings).toHaveLength(1)
    expect(warnings[0]).toContain('has no catalog yet')
    expect(read('2026-12-23').updatedAt).toBe('2026-12-23T06:00:00Z')
    expect(read('2026-12-23', FULL).models['anthropic/claude-opus-5-6'].sources).toBeDefined()
  })

  it('continues the history of the published catalog', async () => {
    const { publish, read, warnings, upstream } = site()
    await publish('2026-12-23', 'nothing')
    const sources = fixtureSources()
    sources.modelsDev.anthropic.models['claude-opus-4-6'].cost = { input: 4, output: 25 }
    writeUpstream(upstream, sources)
    await publish('2026-12-24', '2026-12-23')
    expect(warnings).toHaveLength(1)
    expect(read('2026-12-24').models['anthropic/claude-opus-4-6'].prices.map(({ from, usdPerMtok }) => [from, usdPerMtok.input])).toEqual([
      [undefined, 5],
      ['2026-12-24', 4],
    ])
  })

  it('publishes the last files again when a source fails', async () => {
    const { publish, bytes, warnings, upstream } = site()
    await publish('2026-12-23', 'nothing')
    rmSync(join(upstream, 'catwalk.json'))
    expect(await publish('2026-12-24', '2026-12-23')).toContain('the last catalog again')
    expect(warnings[1]).toContain('Catwalk')
    for (const file of [CATALOG, FULL])
      expect(bytes('2026-12-24', file).equals(bytes('2026-12-23', file))).toBe(true)
  })

  it('fails when a source fails and nothing is published yet', async () => {
    const { publish, upstream } = site()
    rmSync(join(upstream, 'catwalk.json'))
    await expect(publish('2026-12-23', 'nothing')).rejects.toThrow('Catwalk')
  })

  it('fails rather than lose the history of a catalog that it cannot read', async () => {
    const { publish, root } = site()
    mkdirSync(join(root, 'broken'))
    writeFileSync(join(root, 'broken', CATALOG), '<html>')
    await expect(publish('2026-12-23', 'broken')).rejects.toThrow()
    expect(() => readFileSync(join(root, '2026-12-23', CATALOG))).toThrow()
  })
})

describe('the daily run of the site workflow', () => {
  const workflow = Bun.YAML.parse(readFileSync(join(ROOT, '.github/workflows/publish-site.yaml'), 'utf8'))

  it('starts once a day', () => {
    expect(workflow.on.schedule).toHaveLength(1)
    expect(workflow.on.schedule[0].cron).toMatch(/^\d+ \d+ \* \* \*$/)
  })

  it('writes the catalog after the build of the site and before the deployment', () => {
    // The build removes the files that it did not write, and the deployment replaces the whole site.
    const step = part => workflow.jobs.publish.steps.findIndex(({ run }) => run?.includes(part))
    expect(step('task site')).toBeGreaterThan(-1)
    expect(step('task publish-model-catalog')).toBeGreaterThan(step('task site'))
    expect(step('wrangler deploy')).toBeGreaterThan(step('task publish-model-catalog'))
  })

  it('starts also when a file of the catalog changes', () => {
    const files = readdirSync(join(ROOT, 'scripts'))
      .filter(name => /(?:^|-)model-catalog(?:-[a-z]+)?\.(?:mjs|json)$/.test(name) && !name.includes('test-support'))
    expect(files).toContain('publish-model-catalog.mjs')
    expect(workflow.on.push.paths).toEqual(expect.arrayContaining(files.map(name => `scripts/${name}`)))
  })

  it('publishes the files at the address that the Worker downloads', () => {
    const taskfile = Bun.YAML.parse(readFileSync(join(ROOT, 'Taskfile.yaml'), 'utf8'))
    expect(taskfile.tasks['publish-model-catalog'].cmds.join(',')).toContain('--out-dir site/public/models')
    const service = readFileSync(join(ROOT, 'backend/internal/worker/modelcatalog/service.go'), 'utf8')
    expect(service).toContain(`DefaultURL = "${PUBLISHED_CATALOG_URL}/model-catalog.json.gz"`)
    expect(PUBLISHED_CATALOG_URL).toBe('https://leapmux.dev/models')
  })
})
