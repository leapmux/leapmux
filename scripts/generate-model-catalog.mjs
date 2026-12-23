#!/usr/bin/env bun
// Generate the model catalog and the embedded pricing catalog from the cached sources and model-catalog-rules.json.
//
// The same input gives the same bytes, so sync-generated keeps the modification times and the Go build cache stays warm.
//
// Usage:
//   bun scripts/generate-model-catalog.mjs --sources DIR --rules PATH --catalog PATH --pricing PATH

import { createHash } from 'node:crypto'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { CATALOG_SOURCES } from './model-catalog-sources.mjs'
import { derivePricingCatalog, mergeModelCatalog, pricingStatistics } from './model-catalog.mjs'

function usage(message) {
  process.stderr.write(`generate-model-catalog: ${message}\n`)
  process.exit(2)
}

function parseArgs(argv) {
  const options = {
    sources: '',
    rules: '',
    catalog: '',
    pricing: '',
  }
  for (let i = 0; i < argv.length; i += 2) {
    const name = argv[i].replace(/^--/, '')
    if (!Object.hasOwn(options, name))
      usage(`unexpected argument: ${argv[i]}`)
    options[name] = argv[i + 1] ?? usage(`${argv[i]} requires a path`)
  }
  for (const [name, value] of Object.entries(options)) {
    if (!value)
      usage(`--${name} is required`)
  }
  return options
}

/** Write each entry of a large table on its own line, so a person can search the file and compare two versions. */
export function serializeCatalog(catalog) {
  const fields = Object.entries(catalog).map(([field, value]) => {
    const entries = typeof value === 'object'
      ? Object.entries(value).map(([key, entry]) => `    ${JSON.stringify(key)}: ${JSON.stringify(entry)}`)
      : []
    return `  ${JSON.stringify(field)}: ${entries.length > 0
      ? `{\n${entries.join(',\n')}\n  }`
      : JSON.stringify(value)}`
  })
  return `{\n${fields.join(',\n')}\n}\n`
}

export function generateModelCatalogFiles({ sources: directory, rules: rulesPath, catalog: catalogPath, pricing: pricingPath }) {
  const read = path => readFileSync(path, 'utf8')
  const rulesText = read(rulesPath)
  const rules = JSON.parse(rulesText)
  const metadata = JSON.parse(read(join(directory, 'metadata.json')))
  const sources = Object.fromEntries(CATALOG_SOURCES.map(({ id, file }) => [
    id,
    JSON.parse(read(join(directory, file))),
  ]))
  // The rules change prices also, so they are a part of the version.
  const digest = createHash('sha256').update(metadata.digest).update(rulesText).digest('hex')
  const catalog = mergeModelCatalog({
    sources,
    metadata: { ...metadata, digest },
    rules,
  })
  const { pricing, skippedAliases } = derivePricingCatalog(catalog, rules)
  for (const [path, content] of [
    [catalogPath, catalog],
    [pricingPath, pricing],
  ]) {
    mkdirSync(dirname(path), { recursive: true })
    writeFileSync(path, serializeCatalog(content))
  }
  return {
    version: catalog.version,
    statistics: pricingStatistics(catalog),
    skippedAliases,
  }
}

if (import.meta.main) {
  try {
    const { version, statistics, skippedAliases } = generateModelCatalogFiles(parseArgs(process.argv.slice(2)))
    const { models, priced, ...bases } = statistics
    process.stdout.write(`generate-model-catalog: wrote ${models} models, ${priced} with a price (${Object.entries(bases).map(([basis, count]) => `${basis} ${count}`).join(', ')}), version ${version}\n`)
    if (skippedAliases.length > 0)
      process.stdout.write(`generate-model-catalog: no source has a price for the target of these aliases in model-catalog-rules.json: ${skippedAliases.join(', ')}\n`)
  }
  catch (error) {
    process.stderr.write(`generate-model-catalog: ${error.message}\n`)
    process.exit(1)
  }
}
