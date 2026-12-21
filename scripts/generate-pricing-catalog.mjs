#!/usr/bin/env bun
// Merge the cached LiteLLM model pricing table with the committed baseline
// catalog into backend/internal/worker/usage/generated/pricing_catalog.json.
//
// Merge precedence:
//   1. Start from the committed baseline catalog (models + aliases).
//   2. Overlay every valid priced chat/responses/completion model from LiteLLM
//      so weekly refreshes pick up upstream rate changes and new models.
//   3. Preserve baseline models absent from LiteLLM and all curated aliases.
//
// Output is deterministic for identical inputs so sync-generated preserves
// modification times and keeps Go build caches warm.
//
// Usage:
//   bun scripts/generate-pricing-catalog.mjs \
//     --upstream PATH [--metadata PATH] --baseline PATH --out PATH

import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname } from 'node:path'
import process from 'node:process'

const ALLOWED_MODES = new Set(['chat', 'responses', 'completion'])
const MICROS_PER_TOKEN_MULTIPLIER = 1e12 // 1_000_000 tokens * 1_000_000 micros/USD
const ISO_UTC_PATTERN = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?Z$/
const RATE_FIELDS = [
  'inputUsdPerMtokMicros',
  'cacheReadUsdPerMtokMicros',
  'cacheWriteUsdPerMtokMicros',
  'outputUsdPerMtokMicros',
  'reasoningUsdPerMtokMicros',
]

function usage(message) {
  process.stderr.write(`generate-pricing-catalog: ${message}\n`)
  process.exit(2)
}

function parseArgs(argv) {
  let upstream = ''
  let metadata = ''
  let baseline = ''
  let out = ''
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    switch (arg) {
      case '--upstream':
        upstream = argv[++i] ?? usage('--upstream requires a file path')
        break
      case '--metadata':
        metadata = argv[++i] ?? usage('--metadata requires a file path')
        break
      case '--baseline':
        baseline = argv[++i] ?? usage('--baseline requires a file path')
        break
      case '--out':
        out = argv[++i] ?? usage('--out requires a file path')
        break
      default:
        usage(`unexpected argument: ${arg}`)
    }
  }
  if (!upstream)
    usage('--upstream is required')
  if (!baseline)
    usage('--baseline is required')
  if (!out)
    usage('--out is required')
  return { upstream, metadata, baseline, out }
}

/**
 * Convert a USD-per-token float to integer micro-USD per 1M tokens.
 * Returns null when value is not a finite non-negative number within safe integer range.
 */
export function toUsdPerMtokMicros(costPerToken) {
  if (typeof costPerToken !== 'number' || !Number.isFinite(costPerToken) || costPerToken < 0)
    return null
  const scaled = Math.round(costPerToken * MICROS_PER_TOKEN_MULTIPLIER)
  if (!Number.isSafeInteger(scaled) || scaled < 0)
    return null
  return scaled
}

/**
 * Convert one LiteLLM model entry into ModelRates, or return null when the
 * entry is not a priced chat/responses/completion model.
 */
export function parseLitellmEntry(entry) {
  if (!entry || typeof entry !== 'object' || Array.isArray(entry))
    return null
  if (!ALLOWED_MODES.has(entry.mode))
    return null

  const input = toUsdPerMtokMicros(entry.input_cost_per_token)
  const output = toUsdPerMtokMicros(entry.output_cost_per_token)
  if (input === null || output === null)
    return null
  // Skip unpriced/free placeholder rows so the resolver reports UNPRICED
  // rather than fabricating a priced $0.00 estimate.
  if (input === 0 && output === 0)
    return null

  const cacheRead = toUsdPerMtokMicros(entry.cache_read_input_token_cost) ?? input
  const cacheWrite = toUsdPerMtokMicros(entry.cache_creation_input_token_cost) ?? input
  const reasoning = toUsdPerMtokMicros(entry.output_cost_per_reasoning_token) ?? output

  return {
    inputUsdPerMtokMicros: input,
    cacheReadUsdPerMtokMicros: cacheRead,
    cacheWriteUsdPerMtokMicros: cacheWrite,
    outputUsdPerMtokMicros: output,
    reasoningUsdPerMtokMicros: reasoning,
  }
}

function normalizeModelKey(raw) {
  return String(raw).trim().toLowerCase()
}

function sortRecord(record) {
  const out = {}
  for (const key of Object.keys(record).sort((a, b) => a.localeCompare(b)))
    out[key] = record[key]
  return out
}

/**
 * Validate a catalog object against the invariants of pricing_catalog.schema.json
 * without requiring external dependencies.
 */
export function validateCatalogObject(catalog) {
  if (!catalog || typeof catalog !== 'object' || Array.isArray(catalog))
    throw new Error('catalog must be a JSON object')
  if (typeof catalog.version !== 'string' || catalog.version.length === 0)
    throw new Error('catalog.version must be a non-empty string')
  if (typeof catalog.source !== 'string' || catalog.source.length === 0)
    throw new Error('catalog.source must be a non-empty string')
  if (typeof catalog.updatedAt !== 'string' || !ISO_UTC_PATTERN.test(catalog.updatedAt))
    throw new Error(`catalog.updatedAt must be an ISO UTC timestamp, got ${JSON.stringify(catalog.updatedAt)}`)
  if (!catalog.models || typeof catalog.models !== 'object' || Array.isArray(catalog.models))
    throw new Error('catalog.models must be an object')
  if (Object.keys(catalog.models).length === 0)
    throw new Error('catalog.models must contain at least one model')

  for (const [modelKey, rates] of Object.entries(catalog.models)) {
    if (!modelKey || !rates || typeof rates !== 'object' || Array.isArray(rates))
      throw new Error(`invalid rates object for model ${JSON.stringify(modelKey)}`)
    const keys = Object.keys(rates)
    if (keys.length !== RATE_FIELDS.length)
      throw new Error(`model ${JSON.stringify(modelKey)} has unexpected rate fields`)
    for (const field of RATE_FIELDS) {
      const value = rates[field]
      if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0)
        throw new Error(`model ${JSON.stringify(modelKey)}.${field} must be a non-negative integer`)
    }
  }

  if (!catalog.aliases || typeof catalog.aliases !== 'object' || Array.isArray(catalog.aliases))
    throw new Error('catalog.aliases must be an object')
  for (const [aliasKey, target] of Object.entries(catalog.aliases)) {
    if (!aliasKey || typeof target !== 'string' || target.length === 0)
      throw new Error(`invalid alias entry ${JSON.stringify(aliasKey)} -> ${JSON.stringify(target)}`)
  }
}

/**
 * Merge parsed LiteLLM upstream JSON, optional fetch metadata, and parsed
 * baseline catalog into a deterministic PricingCatalog object.
 */
export function mergePricingCatalog({ upstream, metadata = null, baseline, upstreamHash }) {
  validateCatalogObject(baseline)
  if (!upstream || typeof upstream !== 'object' || Array.isArray(upstream))
    throw new Error('upstream pricing payload must be a JSON object')

  const models = {}
  for (const [rawKey, rates] of Object.entries(baseline.models)) {
    const key = normalizeModelKey(rawKey)
    if (key)
      models[key] = { ...rates }
  }

  let upstreamAccepted = 0
  for (const [rawKey, entry] of Object.entries(upstream)) {
    const key = normalizeModelKey(rawKey)
    if (!key || key === 'sample_spec' || /\s/.test(key))
      continue
    const rates = parseLitellmEntry(entry)
    if (!rates)
      continue
    models[key] = rates
    upstreamAccepted++
  }

  if (upstreamAccepted === 0)
    throw new Error('upstream pricing payload produced zero valid priced models')

  const aliases = {}
  for (const [rawKey, rawTarget] of Object.entries(baseline.aliases)) {
    const key = normalizeModelKey(rawKey)
    const target = normalizeModelKey(rawTarget)
    if (key && target)
      aliases[key] = target
  }

  const updatedAt = (typeof metadata?.fetchedAt === 'string' && ISO_UTC_PATTERN.test(metadata.fetchedAt))
    ? metadata.fetchedAt
    : baseline.updatedAt
  const datePrefix = updatedAt.slice(0, 10)
  const digest = (upstreamHash || createHash('sha256').update(JSON.stringify(upstream)).digest('hex')).slice(0, 12)

  const merged = {
    version: `${datePrefix}-litellm-${digest}`,
    source: 'litellm+baseline',
    updatedAt,
    models: sortRecord(models),
    aliases: sortRecord(aliases),
  }
  validateCatalogObject(merged)
  return { catalog: merged, upstreamAccepted }
}

export function generatePricingCatalogFile({ upstreamPath, metadataPath, baselinePath, outPath }) {
  const upstreamRaw = readFileSync(upstreamPath, 'utf8')
  const baselineRaw = readFileSync(baselinePath, 'utf8')
  const upstream = JSON.parse(upstreamRaw)
  const baseline = JSON.parse(baselineRaw)
  let metadata = null
  if (metadataPath && existsSync(metadataPath))
    metadata = JSON.parse(readFileSync(metadataPath, 'utf8'))

  const upstreamHash = createHash('sha256').update(upstreamRaw).digest('hex')
  const { catalog, upstreamAccepted } = mergePricingCatalog({
    upstream,
    metadata,
    baseline,
    upstreamHash,
  })

  mkdirSync(dirname(outPath), { recursive: true })
  writeFileSync(outPath, `${JSON.stringify(catalog, null, 2)}\n`, 'utf8')
  return {
    version: catalog.version,
    totalModels: Object.keys(catalog.models).length,
    upstreamAccepted,
    totalAliases: Object.keys(catalog.aliases).length,
  }
}

if (import.meta.main) {
  const { upstream, metadata, baseline, out } = parseArgs(process.argv.slice(2))
  try {
    const stats = generatePricingCatalogFile({
      upstreamPath: upstream,
      metadataPath: metadata,
      baselinePath: baseline,
      outPath: out,
    })
    process.stdout.write(
      `generate-pricing-catalog: wrote ${stats.totalModels} models (${stats.upstreamAccepted} from LiteLLM) and ${stats.totalAliases} aliases (${stats.version})\n`,
    )
  }
  catch (err) {
    const detail = err instanceof Error
      ? err.message
      : String(err)
    process.stderr.write(`generate-pricing-catalog: ${detail}\n`)
    process.exit(1)
  }
}
