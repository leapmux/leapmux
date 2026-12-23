// Merge the upstream sources into one model catalog, and derive the embedded pricing catalog from it.
//
// The catalog has one entry for each model of each provider, because the same model costs a different amount at another
// provider. The provider IDs are those of models.dev, which lists the most providers. model-catalog-rules.json maps the
// names of the other sources to them.
//
// Model IDs match without regard to case, and in no looser way. Measured on 2026-12-23: once the provider names
// agreed, the exact ID joined 3,119 models. A rule that treats "4.6" as "4-6" joined no more, and one that drops a
// release date joined models with different prices, such as gpt-4o and gpt-4o-2024-05-13.

import { CATALOG_SOURCES, compact } from './model-catalog-sources.mjs'

/** The rates of the embedded pricing catalog, each with the rate that stands in for an unknown one. */
const EMBEDDED_RATES = {
  inputUsdPerMtokMicros: ['input'],
  cacheReadUsdPerMtokMicros: ['cacheRead', 'input'],
  cacheWriteUsdPerMtokMicros: ['cacheWrite', 'input'],
  outputUsdPerMtokMicros: ['output'],
  reasoningUsdPerMtokMicros: ['reasoning', 'output'],
}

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

/**
 * Choose one value from the values of several sources.
 *
 * More than half of the sources decide. Otherwise the source that comes first in the tie-break order decides.
 */
function vote(ballots) {
  const groups = new Map()
  for (const { source, value } of ballots) {
    groups.set(value, [
      ...groups.get(value) ?? [],
      source,
    ])
  }
  const winner = [...groups].find(([, sources]) => sources.length > ballots.length / 2)
  if (winner) {
    const basis = ballots.length === 1
      ? 'single'
      : groups.size === 1
        ? 'unanimous'
        : 'majority'
    return { value: winner[0], sources: winner[1], basis }
  }
  const { value } = ballots[0]
  return {
    value,
    sources: groups.get(value),
    basis: 'tieBreak',
  }
}

/**
 * Choose the price of one model.
 *
 * The sources vote on the input and the output rate together, so the result is a price that somebody charges. Only the
 * sources with that price vote on each other rate.
 *
 * @param {Array<{source: string, pricing: object | null}>} candidates in the tie-break order
 * @param {object} [verified] a price that a person checked on the page of the provider; it wins over every vote
 */
export function choosePricing(candidates, verified) {
  if (verified) {
    return {
      usdPerMtok: verified.usdPerMtok,
      basis: 'verified',
      from: [verified.source],
    }
  }
  const priced = candidates.filter(candidate => candidate.pricing)
  if (priced.length === 0)
    return undefined
  const pair = ({ usdPerMtok }) => `${usdPerMtok.input}/${usdPerMtok.output}`
  const { sources, basis } = vote(priced.map(({ source, pricing }) => ({
    source,
    value: pair(pricing),
  })))
  const winners = priced.filter(({ source }) => sources.includes(source))
  const usdPerMtok = {}
  for (const rate of new Set(winners.flatMap(({ pricing }) => Object.keys(pricing.usdPerMtok)))) {
    usdPerMtok[rate] = vote(winners
      .filter(({ pricing }) => pricing.usdPerMtok[rate] !== undefined)
      .map(({ source, pricing }) => ({ source, value: pricing.usdPerMtok[rate] }))).value
  }
  const first = field => winners.find(({ pricing }) => pricing[field])?.pricing[field]
  return {
    usdPerMtok,
    basis,
    from: sources,
    ...compact({
      tiers: first('tiers'),
      modes: first('modes'),
    }),
  }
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

function activeVerifiedPrices(rules, date) {
  const prices = new Map()
  for (const entry of rules.verifiedPrices) {
    if (entry.until && entry.until < date)
      continue
    for (const provider of entry.providers) {
      for (const model of entry.models)
        prices.set(`${provider}/${model}`, entry)
    }
  }
  return prices
}

/**
 * Merge the parsed sources into the model catalog.
 *
 * @param {object} input
 * @param {Record<string, unknown>} input.sources the parsed file of each source, by source ID
 * @param {object} input.metadata when and from where each file was downloaded
 * @param {object} input.rules model-catalog-rules.json
 */
export function mergeModelCatalog({ sources, metadata, rules }) {
  const date = metadata.fetchedAt.slice(0, 10)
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
  const verified = activeVerifiedPrices(rules, date)
  return {
    schemaVersion: 1,
    version: `${date}-${metadata.digest.slice(0, 12)}`,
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
    providers: sorted(Object.fromEntries(Object.entries(providers).map(([id, entry]) => [
      id,
      {
        ...mergeFields(entry.fields),
        sources: entry.sources,
      },
    ]))),
    models: sorted(Object.fromEntries(Object.entries(models).map(([key, { provider, id, fields, candidates, sources: records }]) => [
      key,
      {
        provider,
        id,
        ...mergeFields(fields),
        ...compact({
          pricing: choosePricing(candidates, verified.get(key)),
        }),
        sources: records,
      },
    ]))),
  }
}

function embeddedRates(usdPerMtok) {
  return Object.fromEntries(Object.entries(EMBEDDED_RATES).map(([field, rates]) => [
    field,
    Math.round(usdPerMtok[rates.find(rate => usdPerMtok[rate] !== undefined)] * 1e6),
  ]))
}

/**
 * The other spelling of the version in a model ID: "claude-opus-4-6" for "claude-opus-4.6", and the reverse. GitHub
 * Copilot and other agents report a spelling that the vendor does not use.
 */
export function otherVersionSpelling(id) {
  const other = /(?<![\d.])\d{1,2}\.\d{1,2}(?![\d.])/.test(id)
    ? id.replace(/(?<![\d.])(\d{1,2})\.(\d{1,2})(?![\d.])/, '$1-$2')
    : id.replace(/(?<=[a-z]-)(\d{1,2})-(\d{1,2})(?![\d-]*\d{4})(?=-|$)/, '$1.$2')
  return other === id
    ? undefined
    : other
}

/** The newest priced model of a family, such as Claude Opus 5.6 for "anthropic/claude-opus". */
function newestOfFamily(catalog, family) {
  const [provider, name] = family.split('/')
  return Object.values(catalog.models)
    .filter(model => model.provider === provider && model.family === name && model.pricing && model.releaseDate && !model.status)
    .sort((a, b) => compareText(b.releaseDate, a.releaseDate) || compareText(a.id, b.id))[0]
}

/**
 * Derive the pricing catalog that the Worker embeds.
 *
 * It lists each priced model under "<provider>/<id>" and under its keys in LiteLLM. An agent that calls the vendor
 * itself reports the ID alone, so a model of a first-party provider also has that key.
 *
 * An alias whose target has no price is left out and reported in `skippedAliases`. The upstream sources drop old models
 * at any time, and that must not stop a build.
 */
export function derivePricingCatalog(catalog, rules) {
  const models = {}
  const priced = Object.entries(catalog.models).filter(([, model]) => model.pricing)
  for (const [key, model] of priced) {
    const rates = embeddedRates(model.pricing.usdPerMtok)
    models[key] = rates
    for (const record of model.sources.litellm ?? [])
      models[record.key.toLowerCase()] ??= rates
  }
  const firstParty = new Map()
  for (const provider of rules.firstPartyProviders) {
    for (const [, model] of priced.filter(([, entry]) => entry.provider === provider)) {
      const id = model.id.toLowerCase()
      if (!firstParty.has(id))
        firstParty.set(id, embeddedRates(model.pricing.usdPerMtok))
    }
  }
  // The price of the vendor wins over a bare LiteLLM key, which can belong to a reseller such as Vertex AI.
  for (const [id, rates] of firstParty)
    models[id] = rates

  const aliases = {}
  for (const id of firstParty.keys()) {
    const other = otherVersionSpelling(id)
    if (other && !models[other])
      aliases[other] = id
  }
  const curated = {
    ...rules.aliases,
    ...Object.fromEntries(Object.entries(rules.familyAliases).map(([alias, family]) => [
      alias,
      newestOfFamily(catalog, family)?.id.toLowerCase(),
    ])),
  }
  const skippedAliases = []
  for (const [alias, target] of Object.entries(curated)) {
    if (models[alias])
      continue
    if (target && models[target])
      aliases[alias] = target
    else
      skippedAliases.push(alias)
  }
  return {
    pricing: {
      version: catalog.version,
      source: rules.tieBreakOrder.join('+'),
      updatedAt: catalog.updatedAt,
      models: sorted(models),
      aliases: sorted(aliases),
    },
    skippedAliases,
  }
}

/** Count how the prices were chosen, for the log of the build. */
export function pricingStatistics(catalog) {
  const statistics = {
    models: 0,
    priced: 0,
    single: 0,
    unanimous: 0,
    majority: 0,
    tieBreak: 0,
    verified: 0,
  }
  for (const { pricing } of Object.values(catalog.models)) {
    statistics.models++
    if (pricing) {
      statistics.priced++
      statistics[pricing.basis]++
    }
  }
  return statistics
}
