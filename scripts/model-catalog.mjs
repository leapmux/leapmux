// Merge the upstream sources into one model catalog.
//
// The catalog has one entry for each model of each provider, because the same model costs a different amount at another
// provider. The provider IDs are those of models.dev, which lists the most providers. model-catalog-rules.json maps the
// names of the other sources to them.
//
// Model IDs match without regard to case, and in no looser way. Measured on 2026-12-23: once the provider names
// agreed, the exact ID joined 3,119 models. A rule that treats "4.6" as "4-6" joined no more, and one that drops a
// release date joined models with different prices, such as gpt-4o and gpt-4o-2024-05-13.

import { choosePricing, priceOn, pricePeriods } from './model-catalog-prices.mjs'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'

function compareText(a, b) {
  return a < b
    ? -1
    : a > b
      ? 1
      : 0
}

function sorted(object) {
  return Object.fromEntries(Object.entries(object).sort(([a], [b]) => compareText(a, b)))
}

/** Join the fields of several records. The first record that states a value decides it. */
function mergeFields(fields) {
  const merged = {}
  for (const record of fields) {
    for (const [field, value] of Object.entries(record)) {
      if (merged[field] === undefined)
        merged[field] = value
      else if (typeof value === 'object' && !Array.isArray(value) && !Array.isArray(merged[field]))
        merged[field] = mergeFields([merged[field], value])
    }
  }
  return merged
}

/** Read every source, and collect the records of each provider and of each model under one key. */
function collectRecords(sources, rules, date) {
  const providers = {}
  const models = {}
  // Read the sources in the tie-break order, so each list below is in that order also.
  for (const sourceId of rules.tieBreakOrder) {
    const source = CATALOG_SOURCES.find(({ id }) => id === sourceId)
    if (!source || sources[sourceId] === undefined)
      throw new Error(`the tie-break order lists ${sourceId}, which is no source with data`)
    const canonical = provider => rules.providerAliases[sourceId]?.[provider] ?? provider
    const read = source.read(sources[sourceId], { date })
    if (read.records.length === 0)
      throw new Error(`${source.name} contains no model`)
    for (const { provider, fields, record } of read.providers) {
      const entry = providers[canonical(provider)] ??= { fields: [], sources: {} }
      entry.fields.push(fields)
      ;(entry.sources[sourceId] ??= []).push({ key: provider, record })
    }
    for (const { provider, id, key, fields, pricing, record } of read.records) {
      const name = canonical(provider)
      const entry = models[`${name}/${id}`.toLowerCase()] ??= {
        provider: name,
        id,
        fields: [],
        candidates: [],
        sources: {},
      }
      entry.fields.push(fields)
      // A source can list one model under several keys. Its first priced record votes, so each source has one vote.
      const own = entry.candidates.find(candidate => candidate.source === sourceId)
      if (!own)
        entry.candidates.push({ source: sourceId, pricing })
      else
        own.pricing ??= pricing
      ;(entry.sources[sourceId] ??= []).push({ key, record })
    }
  }
  return { providers, models }
}

function verifiedPricesByModel(rules) {
  const prices = new Map()
  for (const entry of rules.verifiedPrices) {
    for (const key of entry.providers.flatMap(provider => entry.models.map(model => `${provider}/${model}`))) {
      prices.set(key, [
        ...prices.get(key) ?? [],
        entry,
      ])
    }
  }
  return prices
}

/** The key of the newest priced model of a family, such as Claude Opus 5.6 for "anthropic/claude-opus". */
function newestOfFamily(models, family) {
  const [provider, name] = family.split('/')
  return Object.entries(models)
    .filter(([, model]) => model.provider === provider && model.family === name && model.prices && model.releaseDate && !model.status)
    .sort(([a, x], [b, y]) => compareText(y.releaseDate, x.releaseDate) || compareText(a, b))[0]?.[0]
}

/**
 * The other names of the models: each name, and the key of its model.
 *
 * An agent that calls the vendor itself reports the ID alone, so a model of a first-party provider has that name. The
 * others are the keys of LiteLLM and the names in the rules. An agent can also report a spelling that no source has, such
 * as gpt-5-6-terra-medium. The Worker matches those (backend/internal/worker/modelcatalog/match.go).
 */
function modelNames(models, rules, previous) {
  const names = {}
  const add = (name, key) => {
    if (name !== undefined && key !== undefined && !models[name])
      names[name] ??= key
  }
  const firstParty = new Map()
  for (const provider of rules.firstPartyProviders) {
    for (const [key, model] of Object.entries(models)) {
      const id = model.id.toLowerCase()
      if (model.provider === provider && !firstParty.has(id))
        firstParty.set(id, key)
    }
  }
  // The vendor comes before a bare LiteLLM key, which can belong to a reseller such as Vertex AI.
  for (const [id, key] of firstParty)
    add(id, key)
  for (const [key, model] of Object.entries(models)) {
    for (const record of model.sources?.litellm ?? [])
      add(record.key.toLowerCase(), key)
  }
  for (const [name, family] of Object.entries(rules.familyAliases))
    add(name, newestOfFamily(models, family))
  for (const [name, id] of Object.entries(rules.aliases))
    add(name, firstParty.get(id))
  for (const [name, key] of Object.entries(previous?.names ?? {})) {
    if (models[key])
      add(name, key)
  }
  return sorted(names)
}

/**
 * Merge the parsed sources into the model catalog.
 *
 * @param {object} input
 * @param {Record<string, unknown>} input.sources the parsed file of each source, by source ID
 * @param {object} input.metadata when and from where each file was downloaded
 * @param {object} input.rules model-catalog-rules.json
 * @param {object} [input.previous] the last published catalog, for the prices of earlier days
 */
export function mergeModelCatalog({ sources, metadata, rules, previous }) {
  const today = metadata.fetchedAt.slice(0, 10)
  const collected = collectRecords(sources, rules, today)
  const verified = verifiedPricesByModel(rules)
  // The sources drop old models at any time. The last entry of such a model stays, because its usage still has a price.
  const models = { ...previous?.models }
  for (const [key, { provider, id, fields, candidates, sources: records }] of Object.entries(collected.models)) {
    const prices = pricePeriods({
      voted: choosePricing(candidates),
      history: previous?.models[key]?.prices,
      verified: verified.get(key),
      today,
    })
    models[key] = {
      provider,
      id,
      ...mergeFields(fields),
      ...prices.length > 0
        ? { prices }
        : {},
      sources: records,
    }
  }
  const providers = Object.entries(collected.providers).map(([id, entry]) => [
    id,
    {
      ...mergeFields(entry.fields),
      sources: entry.sources,
    },
  ])
  return {
    schemaVersion: 1,
    version: `${today}-${metadata.digest.slice(0, 12)}`,
    updatedAt: metadata.fetchedAt,
    sources: Object.fromEntries(CATALOG_SOURCES.map(({ id, name, homepage, license }) => [
      id,
      {
        name,
        homepage,
        license,
        ...metadata.sources[id],
      },
    ])),
    vendors: rules.firstPartyProviders,
    providers: sorted(Object.fromEntries(providers)),
    models: sorted(models),
    names: modelNames(models, rules, previous),
  }
}

/** The catalog that LeapMux uses. The original records of the sources make up most of the size, and nothing reads them. */
export function withoutRecords(catalog) {
  const strip = entries => Object.fromEntries(Object.entries(entries).map(([key, { sources: _, ...entry }]) => [key, entry]))
  return {
    ...catalog,
    providers: strip(catalog.providers),
    models: strip(catalog.models),
  }
}

/** Count how the prices of a day were chosen, for the log of the build. */
export function pricingStatistics(catalog) {
  const today = catalog.updatedAt.slice(0, 10)
  const statistics = {
    models: 0,
    priced: 0,
    single: 0,
    unanimous: 0,
    majority: 0,
    tieBreak: 0,
    verified: 0,
  }
  for (const { prices } of Object.values(catalog.models)) {
    statistics.models++
    const price = priceOn(prices, today)
    if (price) {
      statistics.priced++
      statistics[price.basis]++
    }
  }
  return statistics
}
