#!/usr/bin/env bun
// Generate the compressed model catalog from the cached sources and model-catalog-rules.json.
//
// Usage:
//   bun scripts/generate-model-catalog.mjs --sources DIR --rules PATH --out PATH.gz [--full PATH.gz] [--previous PATH.gz]
//
// --full also writes the catalog with the original records of the sources. --previous gives the last published catalog,
// for the prices of earlier days. The catalog that a program embeds has none, because the program downloads the
// published one.

import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { gunzipSync, gzipSync } from 'node:zlib'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'
import { mergeModelCatalog, pricingStatistics, withoutRecords } from './model-catalog.mjs'

function usage(message) {
  process.stderr.write(`generate-model-catalog: ${message}\n`)
  process.exit(2)
}

function parseArgs(argv) {
  const options = {
    sources: '',
    rules: '',
    out: '',
    full: '',
    previous: '',
  }
  for (let i = 0; i < argv.length; i += 2) {
    const name = argv[i].replace(/^--/, '')
    if (!Object.hasOwn(options, name))
      usage(`unexpected argument: ${argv[i]}`)
    options[name] = argv[i + 1] ?? usage(`${argv[i]} requires a path`)
  }
  for (const name of ['sources', 'rules', 'out']) {
    if (!options[name])
      usage(`--${name} is required`)
  }
  return options
}

export function readCatalog(bytes) {
  return JSON.parse(gunzipSync(bytes).toString('utf8'))
}

/** The same catalog gives the same bytes, so sync-generated keeps the modification time and the Go build cache. */
function writeCatalog(path, catalog) {
  mkdirSync(dirname(path), { recursive: true })
  writeFileSync(path, gzipSync(JSON.stringify(catalog), { level: 9 }))
}

export function generateModelCatalog({ sources: directory, rules: rulesPath, out, full, previous }) {
  const rulesText = readFileSync(rulesPath, 'utf8')
  const metadata = JSON.parse(readFileSync(join(directory, 'metadata.json'), 'utf8'))
  const catalog = mergeModelCatalog({
    sources: Object.fromEntries(CATALOG_SOURCES.map(({ id, file }) => [
      id,
      JSON.parse(readFileSync(join(directory, file), 'utf8')),
    ])),
    // The rules change prices also, so they are a part of the version.
    metadata: {
      ...metadata,
      digest: createHash('sha256').update(metadata.digest).update(rulesText).digest('hex'),
    },
    rules: JSON.parse(rulesText),
    previous: previous
      ? readCatalog(readFileSync(previous))
      : undefined,
  })
  writeCatalog(out, withoutRecords(catalog))
  if (full)
    writeCatalog(full, catalog)
  return {
    version: catalog.version,
    statistics: pricingStatistics(catalog),
  }
}

/** One line for the log of a build. */
export function describeCatalog({ version, statistics }) {
  const { models, priced, ...bases } = statistics
  return `${models} models, ${priced} with a price (${Object.entries(bases).map(([basis, count]) => `${basis} ${count}`).join(', ')}), version ${version}`
}

if (import.meta.main) {
  try {
    process.stdout.write(`generate-model-catalog: wrote ${describeCatalog(generateModelCatalog(parseArgs(process.argv.slice(2))))}\n`)
  }
  catch (error) {
    process.stderr.write(`generate-model-catalog: ${error.message}\n`)
    process.exit(1)
  }
}
