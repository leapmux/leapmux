import type { CatalogModel, ModelCatalog } from './modelCatalog'
import { gzipSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { findPricedModel, unpackModelCatalog, vendorModels } from './modelCatalog'

function price(input: number, from?: string) {
  return {
    ...(from
      ? { from }
      : {}),
    usdPerMtok: { input, output: input * 5 },
  }
}

const CATALOG: ModelCatalog = {
  version: 'v1',
  updatedAt: '2026-12-23T06:00:00Z',
  vendors: ['anthropic', 'google'],
  providers: {},
  models: {
    'anthropic/claude-opus-5-6': {
      provider: 'anthropic',
      id: 'claude-opus-5-6',
      name: 'Claude Opus 5.6',
      prices: [
        price(4),
      ],
    },
    'google/gemini-3.8-flash': {
      provider: 'google',
      id: 'gemini-3.8-flash',
      prices: [
        price(0.75),
        price(1.5, '2027-01-01'),
      ],
    },
    'google/gemini-later': {
      provider: 'google',
      id: 'gemini-later',
      prices: [
        price(1, '2027-01-01'),
      ],
    },
    'host/free-model': { provider: 'host', id: 'free-model' },
  },
  names: {
    'claude-opus-5-6': 'anthropic/claude-opus-5-6',
    'opus': 'anthropic/claude-opus-5-6',
    'vertex_ai/claude-opus-5-6': 'anthropic/claude-opus-5-6',
    'gemini-3.8-flash': 'google/gemini-3.8-flash',
    'gemini-later': 'google/gemini-later',
    'free-model': 'host/free-model',
  },
}

describe('unpackModelCatalog', () => {
  it('unpacks the bytes of the Worker', async () => {
    expect(await unpackModelCatalog(gzipSync(JSON.stringify(CATALOG)))).toEqual(CATALOG)
  })

  it('refuses bytes that are no catalog', async () => {
    const damaged = 'Failed to read response body'
    await expect(unpackModelCatalog(new Uint8Array())).rejects.toThrow(damaged)
    await expect(unpackModelCatalog(new TextEncoder().encode('<html>'))).rejects.toThrow(damaged)
    await expect(unpackModelCatalog(gzipSync('<html>'))).rejects.toThrow('is not valid JSON')
  })
})

describe('findPricedModel', () => {
  const find = (name: string, at = '2026-12-23T12:00:00Z') => findPricedModel(CATALOG, name, new Date(at))

  it.each([
    'claude-opus-5-6',
    'opus',
    ' Claude-Opus-5-6 ',
    'anthropic/claude-opus-5-6',
  ])('finds %s', (name) => {
    expect(find(name)?.model.name).toBe('Claude Opus 5.6')
    expect(find(name)?.price.usdPerMtok).toEqual({ input: 4, output: 20 })
  })

  it('uses the price of the UTC day', () => {
    expect(find('gemini-3.8-flash', '2026-12-31T23:59:59Z')?.price.usdPerMtok.input).toBe(0.75)
    expect(find('gemini-3.8-flash', '2027-01-01T00:00:00Z')?.price.usdPerMtok.input).toBe(1.5)
    expect(find('gemini-later')).toBeUndefined()
  })

  it.each([
    '',
    'unknown',
    'free-model',
    'claude-opus-5.6',
    'constructor',
  ])('finds no price for "%s"', (name) => {
    expect(find(name)).toBeUndefined()
  })
})

describe('vendorModels', () => {
  const model = (provider: string, id: string, more: Partial<CatalogModel> = {}) => ({
    provider,
    id,
    prices: [
      price(1),
    ],
    ...more,
  })
  const catalog: ModelCatalog = {
    ...CATALOG,
    vendors: ['zai', 'anthropic', 'unnamed'],
    providers: {
      anthropic: { name: 'Anthropic' },
      zai: { name: 'Z.AI' },
    },
    models: {
      'zai/GLM-5.3': model('zai', 'GLM-5.3', { mode: 'chat' }),
      'anthropic/claude-old': model('anthropic', 'claude-old', { releaseDate: '2025-01-01' }),
      'anthropic/claude-new': model('anthropic', 'claude-new', { releaseDate: '2026-12-21' }),
      'anthropic/claude-undated': model('anthropic', 'claude-undated'),
      'anthropic/claude-free': { provider: 'anthropic', id: 'claude-free' },
      'anthropic/claude-embedding': model('anthropic', 'claude-embedding', { mode: 'embedding' }),
      'unnamed/alpha': model('unnamed', 'alpha'),
      'reseller/claude-new': model('reseller', 'claude-new'),
      'bedrock/eu.claude-new': model('bedrock', 'eu.claude-new'),
    },
    names: {
      'glm-5.3': 'zai/GLM-5.3',
      'claude-old': 'anthropic/claude-old',
      'claude-new': 'anthropic/claude-new',
      'claude-undated': 'anthropic/claude-undated',
      'claude-free': 'anthropic/claude-free',
      'claude-embedding': 'anthropic/claude-embedding',
      'alpha': 'unnamed/alpha',
      'opus': 'anthropic/claude-new',
      'reseller/other': 'reseller/claude-new',
      'eu.claude-new': 'bedrock/eu.claude-new',
      'gone': 'gone/model',
    },
  }

  it('lists each priced chat model of a vendor once, the newest of a vendor first', () => {
    expect(vendorModels(catalog, new Date('2026-12-23')).map(({ vendor, name }) => `${vendor}: ${name}`)).toEqual([
      'Z.AI: glm-5.3',
      'Anthropic: claude-new',
      'Anthropic: claude-old',
      'Anthropic: claude-undated',
      'unnamed: alpha',
    ])
  })

  it('leaves out a model whose price has not started', () => {
    expect(vendorModels(CATALOG, new Date('2026-12-23')).map(({ name }) => name)).not.toContain('gemini-later')
    expect(vendorModels(CATALOG, new Date('2027-01-01')).map(({ name }) => name)).toContain('gemini-later')
  })
})
