import type { ModelCatalog } from './modelCatalog'
import { gzipSync } from 'node:zlib'
import { describe, expect, it } from 'vitest'
import { findPricedModel, suggestModelNames, unpackModelCatalog } from './modelCatalog'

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
    await expect(unpackModelCatalog(new Uint8Array())).rejects.toThrow()
    await expect(unpackModelCatalog(new TextEncoder().encode('<html>'))).rejects.toThrow()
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

describe('suggestModelNames', () => {
  it('lists the names of the vendors with each word of the text', () => {
    expect(suggestModelNames(CATALOG, 'opus', 10)).toEqual(['opus', 'claude-opus-5-6'])
    expect(suggestModelNames(CATALOG, '5-6 OPUS', 10)).toEqual(['claude-opus-5-6'])
    expect(suggestModelNames(CATALOG, 'gemini', 1)).toEqual(['gemini-later'])
  })

  it.each(['', '  ', 'free', 'vertex_ai'])('lists nothing for "%s"', (text) => {
    expect(suggestModelNames(CATALOG, text, 10)).toEqual([])
  })
})
