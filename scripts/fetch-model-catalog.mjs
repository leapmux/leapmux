#!/usr/bin/env bun
// Download the upstream sources of the model catalog into a cache directory.
//
// The script reads every downloaded file with the reader of its source before it writes anything. An error page or a
// truncated response therefore never enters the weekly cache. It needs every source, because the sources vote on each
// price: a silently absent source changes prices.
//
// Usage:
//   bun scripts/fetch-model-catalog.mjs --out-dir DIR [--base-url URL]
//   bun scripts/fetch-model-catalog.mjs --check DIR
//
// --check exits with 0 when DIR holds every file, and with 1 otherwise. An interrupted restore can leave an empty file.
// --base-url, or MODEL_CATALOG_BASE_URL, replaces the address of each source with URL/<file>. Tests use a file:// URL.

import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'

const MAX_ATTEMPTS = 3
const REQUEST_TIMEOUT_MS = 60_000

function usage(message) {
  process.stderr.write(`fetch-model-catalog: ${message}\n`)
  process.exit(2)
}

function parseArgs(argv) {
  const options = { check: '', outDir: '', baseUrl: process.env.MODEL_CATALOG_BASE_URL ?? '' }
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i]
    if (arg === '--out-dir')
      options.outDir = argv[++i] ?? usage('--out-dir requires a directory')
    else if (arg === '--check')
      options.check = argv[++i] ?? usage('--check requires a directory')
    else if (arg === '--base-url')
      options.baseUrl = argv[++i] ?? usage('--base-url requires a URL')
    else
      usage(`unexpected argument: ${arg}`)
  }
  if (!options.outDir && !options.check)
    usage('--out-dir or --check is required')
  return options
}

/** Download a file, with a few attempts. The error of an HTTP response has its status. */
export async function downloadBytes(url) {
  if (url.startsWith('file://'))
    return readFileSync(fileURLToPath(url))
  let lastError
  for (let attempt = 1; attempt <= MAX_ATTEMPTS; attempt++) {
    try {
      const response = await fetch(url, {
        signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
        headers: { 'user-agent': 'model-catalog-fetcher' },
      })
      if (response.ok)
        return new Uint8Array(await response.arrayBuffer())
      lastError = Object.assign(new Error(`HTTP ${response.status} ${response.statusText} from ${url}`), { status: response.status })
      if (response.status !== 429 && response.status < 500)
        break
    }
    catch (error) {
      lastError = error
    }
    if (attempt < MAX_ATTEMPTS)
      await Bun.sleep(attempt * 1000)
  }
  throw lastError
}

/**
 * Join the files of the Portkey archive into one object: `{ general: { <provider>: ... }, pricing: { ... } }`.
 */
export async function joinPortkeyArchive(bytes) {
  const joined = { general: {}, pricing: {} }
  for (const [path, file] of await new Bun.Archive(bytes).files()) {
    // The first directory of the archive is "<repository>-<branch>".
    const match = /^[^/]+\/(general|pricing)\/([^/]+)\.json$/.exec(path)
    if (match)
      joined[match[1]][match[2]] = JSON.parse(await file.text())
  }
  return JSON.stringify(joined)
}

async function fetchSource(source, baseUrl, date) {
  const url = baseUrl
    ? `${baseUrl.replace(/\/$/, '')}/${source.file}`
    : source.url
  const bytes = await downloadBytes(url)
  const text = source.archive && !baseUrl
    ? await joinPortkeyArchive(bytes)
    : new TextDecoder().decode(bytes)
  const { records } = source.read(JSON.parse(text), { date })
  const priced = records.filter(record => record.pricing).length
  if (priced === 0)
    throw new Error('the file contains no model with a price')
  return {
    source,
    url,
    text,
    priced,
    sha256: createHash('sha256').update(text).digest('hex'),
  }
}

/** Whether the directory holds the file of every source and the metadata. */
export function hasEverySource(directory) {
  return [
    ...CATALOG_SOURCES.map(({ file }) => file),
    'metadata.json',
  ].every(file => (statSync(join(directory, file), { throwIfNoEntry: false })?.size ?? 0) > 0)
}

export async function fetchModelCatalog({ outDir, baseUrl = '', now = () => new Date() }) {
  const fetchedAt = now().toISOString().replace(/\.\d{3}Z$/, 'Z')
  const results = await Promise.allSettled(CATALOG_SOURCES.map(source => fetchSource(source, baseUrl, fetchedAt.slice(0, 10))))
  const failures = results.flatMap((result, i) => result.status === 'rejected'
    ? [`${CATALOG_SOURCES[i].name}: ${result.reason?.message ?? result.reason}`]
    : [])
  if (failures.length > 0)
    throw new Error(`could not obtain every source.\n${failures.map(failure => `  - ${failure}`).join('\n')}`)

  const files = results.map(result => result.value)
  const digest = createHash('sha256').update(files.map(file => file.sha256).join('\n')).digest('hex')
  mkdirSync(outDir, { recursive: true })
  for (const { source, text } of files)
    writeFileSync(join(outDir, source.file), text)
  const metadata = {
    fetchedAt,
    digest,
    sources: Object.fromEntries(files.map(({ source, url, sha256 }) => [
      source.id,
      { url, sha256 },
    ])),
  }
  writeFileSync(join(outDir, 'metadata.json'), `${JSON.stringify(metadata, null, 2)}\n`)
  return files.map(({ source, priced }) => ({ name: source.name, priced }))
}

if (import.meta.main) {
  const options = parseArgs(process.argv.slice(2))
  if (options.check) {
    process.exit(hasEverySource(options.check)
      ? 0
      : 1)
  }
  try {
    const sources = await fetchModelCatalog(options)
    process.stdout.write(`fetch-model-catalog: cached the prices of ${sources.map(({ name, priced }) => `${priced} models from ${name}`).join(', ')}\n`)
  }
  catch (error) {
    process.stderr.write(`fetch-model-catalog: ${error.message}\n`)
    process.exit(1)
  }
}
