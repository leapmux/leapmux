#!/usr/bin/env bun
// Fetch the upstream LiteLLM model pricing table into a cache directory.
// Supports http(s):// URLs and file:// URLs (for hermetic tests).
// Validates the downloaded payload before writing so an HTML error page or
// truncated response never enters the weekly cache.
//
// Usage:
//   bun scripts/fetch-pricing-catalog.mjs --out-dir DIR [--url URL]

import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

export const DEFAULT_PRICING_CATALOG_URL = 'https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json'
const MAX_ATTEMPTS = 3
const REQUEST_TIMEOUT_MS = 30_000
const ALLOWED_MODES = new Set(['chat', 'responses', 'completion'])

function usage(message) {
  process.stderr.write(`fetch-pricing-catalog: ${message}\n`)
  process.exit(2)
}

function parseArgs(argv) {
  let outDir = ''
  let url = process.env.PRICING_CATALOG_URL || DEFAULT_PRICING_CATALOG_URL
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    switch (arg) {
      case '--out-dir':
        outDir = argv[++i] ?? usage('--out-dir requires a directory')
        break
      case '--url':
        url = argv[++i] ?? usage('--url requires a URL')
        break
      default:
        usage(`unexpected argument: ${arg}`)
    }
  }
  if (!outDir)
    usage('--out-dir is required')
  return { outDir, url }
}

/**
 * Validate that raw bytes parse as a LiteLLM pricing JSON object containing
 * at least one valid chat, responses, or completion model entry.
 */
export function validateUpstreamPricingPayload(rawText) {
  let parsed
  try {
    parsed = JSON.parse(rawText)
  }
  catch (err) {
    const detail = err instanceof Error
      ? err.message
      : String(err)
    throw new Error(`upstream pricing payload is not valid JSON: ${detail}`)
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed))
    throw new Error('upstream pricing payload must be a JSON object')

  let validEntries = 0
  for (const [key, value] of Object.entries(parsed)) {
    if (!key || !value || typeof value !== 'object' || Array.isArray(value))
      continue
    if (!ALLOWED_MODES.has(value.mode))
      continue
    const inp = value.input_cost_per_token
    const out = value.output_cost_per_token
    if (typeof inp === 'number' && Number.isFinite(inp) && inp >= 0
      && typeof out === 'number' && Number.isFinite(out) && out >= 0
      && (inp > 0 || out > 0)) {
      validEntries++
    }
  }
  if (validEntries === 0)
    throw new Error('upstream pricing payload contains no valid priced model entries')
  return validEntries
}

async function sleep(ms) {
  await new Promise(resolve => setTimeout(resolve, ms))
}

async function downloadText(url) {
  if (url.startsWith('file://'))
    return readFileSync(fileURLToPath(url), 'utf8')

  let lastError
  for (let attempt = 1; attempt <= MAX_ATTEMPTS; attempt++) {
    try {
      const response = await fetch(url, {
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
        headers: {
          'accept': 'application/json',
          'user-agent': 'leapmux-pricing-catalog-fetcher',
        },
      })
      if (response.ok)
        return await response.text()
      const retryable = response.status === 429 || response.status >= 500
      lastError = new Error(`HTTP ${response.status} ${response.statusText} from ${url}`)
      if (!retryable)
        throw lastError
    }
    catch (err) {
      lastError = err instanceof Error
        ? err
        : new Error(String(err))
    }
    if (attempt < MAX_ATTEMPTS)
      await sleep(attempt * 1000)
  }
  throw lastError
}

export async function fetchPricingCatalog({ outDir, url = DEFAULT_PRICING_CATALOG_URL, now = () => new Date() }) {
  const rawText = await downloadText(url)
  const validEntries = validateUpstreamPricingPayload(rawText)
  const sha256 = createHash('sha256').update(rawText).digest('hex')
  const fetchedAt = now().toISOString().replace(/\.\d{3}Z$/, 'Z')

  mkdirSync(outDir, { recursive: true })
  writeFileSync(join(outDir, 'litellm_model_prices.json'), rawText, 'utf8')
  writeFileSync(
    join(outDir, 'metadata.json'),
    `${JSON.stringify({
      source: 'litellm',
      url,
      fetchedAt,
      sha256,
      validEntries,
    }, null, 2)}\n`,
    'utf8',
  )
  return { validEntries, sha256, fetchedAt }
}

if (import.meta.main) {
  const { outDir, url } = parseArgs(process.argv.slice(2))
  try {
    const result = await fetchPricingCatalog({ outDir, url })
    process.stdout.write(`fetch-pricing-catalog: cached ${result.validEntries} priced models (${result.sha256.slice(0, 12)})\n`)
  }
  catch (err) {
    const detail = err instanceof Error
      ? err.message
      : String(err)
    process.stderr.write(`fetch-pricing-catalog: ${detail}\n`)
    process.exit(1)
  }
}
